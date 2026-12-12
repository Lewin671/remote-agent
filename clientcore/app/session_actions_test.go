package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func decodeDispatchedCommands(t *testing.T, batch *corev1.EffectBatch) ([]*corev1.DispatchCommandEffect, []*v1.Command) {
	t.Helper()
	var effs []*corev1.DispatchCommandEffect
	var cmds []*v1.Command
	if batch == nil {
		return nil, nil
	}
	for _, eff := range batch.Effects {
		dc := eff.GetTransport().GetDispatchCommand()
		if dc == nil {
			continue
		}
		var cmd v1.Command
		if err := proto.Unmarshal(dc.CommandBytes, &cmd); err != nil {
			t.Fatalf("unmarshal CommandBytes: %v", err)
		}
		effs = append(effs, dc)
		cmds = append(cmds, &cmd)
	}
	return effs, cmds
}

func findUITransientTimer(batch *corev1.EffectBatch, key string) *corev1.ScheduleTimerEffect {
	if batch == nil {
		return nil
	}
	for _, eff := range batch.Effects {
		st := eff.GetLifecycle().GetScheduleTimer()
		if st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && (key == "" || st.Key == key) {
			return st
		}
	}
	return nil
}

func settleCommandOK(c *Core, nowMs int64, dc *corev1.DispatchCommandEffect, res *v1.CommandResult) *corev1.EffectBatch {
	if res == nil {
		res = &v1.CommandResult{}
	}
	if res.Outcome == "" {
		res.Outcome = "executed"
	}
	if res.Reason == "" {
		res.Reason = "ok"
	}
	res.ResultAvailable = true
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
				OuterOutcome:      "executed",
				OuterReason:       "ok",
				RawResult:         testrelay.MustRaw(res),
			},
		}}},
	})
}

func settleCommandFailed(c *Core, nowMs int64, dc *corev1.DispatchCommandEffect, code string) *corev1.EffectBatch {
	return c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:     dc.RequestId,
				AttemptId:     dc.AttemptId,
				Source:        corev1.OutcomeSource_OUTCOME_SOURCE_SERVER,
				NotForwarded:  true,
				AttemptBound:  true,
				TransportCode: code,
			},
		}}},
	})
}

func settleCommandUnknown(c *Core, nowMs int64, dc *corev1.DispatchCommandEffect) *corev1.EffectBatch {
	return c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:     dc.RequestId,
				AttemptId:     dc.AttemptId,
				Source:        corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:  false,
				TransportCode: "network",
			},
		}}},
	})
}

func makeSemanticTestCore(t *testing.T, sess *corev1.DemoSession, models []*v1.ModelInfo) *Core {
	t.Helper()
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("m-on", true, 0, &v1.MachineMeta{
			Hostname:        "DevBox",
			ProtocolVersion: sync.PeerVersion,
			Capabilities: &v1.MachineCapabilities{
				ApprovalAlways: true,
				ScheduledTasks: true,
			},
			Agents: []*v1.AgentInfo{
				{Agent: v1.Agent_AGENT_CLAUDE, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
			},
		}),
	}, []*corev1.DemoSession{sess})

	if len(models) > 0 {
		openBatch := c.Dispatch(&corev1.Event{
			NowMs: 1_791_078_060_100,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{
				SessionOpen: &corev1.SessionOpenAction{SessionId: sess.SessionId},
			}}},
		})
		effs, cmds := decodeDispatchedCommands(t, openBatch)
		for i, cmd := range cmds {
			if cmd.GetListModels() != nil {
				settleCommandOK(c, 1_791_078_060_120, effs[i], &v1.CommandResult{
					Outcome: "executed",
					Kind: &v1.CommandResult_ListModels{
						ListModels: &v1.ListModelsResponse{
							DefaultModel: models[0].Slug,
							Models:       models,
						},
					},
				})
			}
		}
	}
	return c
}

func TestSessionSemanticSimpleAndModeCommands(t *testing.T) {
	sessMeta := &v1.Session{
		Id:     "s-1",
		Cwd:    "/Users/me/proj",
		Agent:  v1.Agent_AGENT_CLAUDE,
		Mode:   v1.ApprovalMode_APPROVAL_MODE_ASK,
		Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
	}

	cases := []struct {
		name      string
		running   bool
		event     *corev1.Event
		checkCmd  func(t *testing.T, cmd *v1.Command)
		slotField func(vm *corev1.SessionViewModel) *corev1.SessionCommandState
		slotKey   string
	}{
		{
			name:    "interrupt",
			running: true,
			event: &corev1.Event{
				NowMs: 1_791_078_061_000,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
					SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
						SessionId: "s-1",
						Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_INTERRUPT,
					},
				}}},
			},
			checkCmd: func(t *testing.T, cmd *v1.Command) {
				if cmd.GetInterrupt().GetSessionId() != "s-1" {
					t.Fatalf("expected Interrupt(s-1), got %+v", cmd.Kind)
				}
			},
			slotField: func(vm *corev1.SessionViewModel) *corev1.SessionCommandState { return vm.Actions.Interrupt },
		},
		{
			name: "stop",
			event: &corev1.Event{
				NowMs: 1_791_078_061_000,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
					SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
						SessionId: "s-1",
						Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_STOP,
					},
				}}},
			},
			checkCmd: func(t *testing.T, cmd *v1.Command) {
				if cmd.GetStopSession().GetSessionId() != "s-1" {
					t.Fatalf("expected StopSession(s-1), got %+v", cmd.Kind)
				}
			},
			slotField: func(vm *corev1.SessionViewModel) *corev1.SessionCommandState { return vm.Actions.End },
		},
		{
			name: "resume",
			event: &corev1.Event{
				NowMs: 1_791_078_061_000,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
					SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
						SessionId: "s-1",
						Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_RESUME,
					},
				}}},
			},
			checkCmd: func(t *testing.T, cmd *v1.Command) {
				if cmd.GetResumeSession().GetSessionId() != "s-1" {
					t.Fatalf("expected ResumeSession(s-1), got %+v", cmd.Kind)
				}
			},
			slotKey: "resume:s-1",
		},
		{
			name: "fork",
			event: &corev1.Event{
				NowMs: 1_791_078_061_000,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
					SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
						SessionId: "s-1",
						Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_FORK,
					},
				}}},
			},
			checkCmd: func(t *testing.T, cmd *v1.Command) {
				if cmd.GetForkSession().GetSessionId() != "s-1" {
					t.Fatalf("expected ForkSession(s-1), got %+v", cmd.Kind)
				}
			},
			slotField: func(vm *corev1.SessionViewModel) *corev1.SessionCommandState { return vm.Actions.Fork },
		},
		{
			name: "compact",
			event: &corev1.Event{
				NowMs: 1_791_078_061_000,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
					SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
						SessionId: "s-1",
						Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_COMPACT,
					},
				}}},
			},
			checkCmd: func(t *testing.T, cmd *v1.Command) {
				if cmd.GetCompact().GetSessionId() != "s-1" {
					t.Fatalf("expected Compact(s-1), got %+v", cmd.Kind)
				}
			},
			slotField: func(vm *corev1.SessionViewModel) *corev1.SessionCommandState { return vm.Actions.Compact },
		},
		{
			name: "set_approval_mode",
			event: &corev1.Event{
				NowMs: 1_791_078_061_000,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetApprovalMode{
					SessionSetApprovalMode: &corev1.SessionSetApprovalModeAction{
						SessionId: "s-1",
						Mode:      v1.ApprovalMode_APPROVAL_MODE_AUTO,
					},
				}}},
			},
			checkCmd: func(t *testing.T, cmd *v1.Command) {
				if cmd.GetSetApprovalMode().GetMode() != v1.ApprovalMode_APPROVAL_MODE_AUTO {
					t.Fatalf("expected SetApprovalMode(AUTO), got %+v", cmd.Kind)
				}
			},
			slotField: func(vm *corev1.SessionViewModel) *corev1.SessionCommandState { return vm.Actions.SetMode },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := testrelay.DemoSession("s-1", "m-on", 0, 1_791_078_060_000, 0, sessMeta, &v1.LiveSnapshot{Running: tc.running})
			c := makeSemanticTestCore(t, s, nil)
			batch := c.Dispatch(tc.event)
			effs, cmds := decodeDispatchedCommands(t, batch)
			if len(cmds) != 1 {
				t.Fatalf("expected 1 dispatched command, got %d", len(cmds))
			}
			if effs[0].MachineId != "m-on" {
				t.Fatalf("expected auto-resolved machine_id m-on, got %q", effs[0].MachineId)
			}
			tc.checkCmd(t, cmds[0])

			// Duplicate click while in flight is deduplicated.
			dupBatch := c.Dispatch(tc.event)
			_, dupCmds := decodeDispatchedCommands(t, dupBatch)
			if len(dupCmds) != 0 {
				t.Fatalf("expected in-flight duplicate to be dropped, got %d cmds", len(dupCmds))
			}

			// Settling OK increments succeeded_seq.
			settleCommandOK(c, 1_791_078_061_200, effs[0], &v1.CommandResult{Outcome: "executed"})
			vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-1"}}})
			if err != nil {
				t.Fatalf("View(Session): %v", err)
			}
			var gotSeq uint64
			if tc.slotField != nil {
				gotSeq = tc.slotField(vm.GetSession()).SucceededSeq
			} else {
				gotSeq = c.m.sessions.uiBySession["s-1"].SlotSucceededSeq[tc.slotKey]
			}
			if gotSeq != 1 {
				t.Fatalf("expected succeeded_seq=1, got %d", gotSeq)
			}
		})
	}
}

func TestSessionRenameSanitizationAndNoOpShortCircuit(t *testing.T) {
	sess := testrelay.DemoSession("s-ren", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
		Id:    "s-ren",
		Cwd:   "/Users/me/proj",
		Title: "Existing Title",
		Agent: v1.Agent_AGENT_CLAUDE,
	}, nil)
	c := makeSemanticTestCore(t, sess, nil)

	// 1. Same title after trim/newline normalization short-circuits without network command and increments succeeded_seq.
	bNoop := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRename{
			SessionRename: &corev1.SessionRenameAction{SessionId: "s-ren", Title: "  Existing\nTitle  "},
		}}},
	})
	if _, cmds := decodeDispatchedCommands(t, bNoop); len(cmds) != 0 {
		t.Fatalf("expected no-op rename to skip network, got %d commands", len(cmds))
	}
	vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ren"}}})
	if vm.GetSession().GetActions().GetRename().GetSucceededSeq() != 1 {
		t.Fatalf("expected succeeded_seq=1 on no-op rename, got %d", vm.GetSession().GetActions().GetRename().GetSucceededSeq())
	}

	// 2. >60 Unicode code points (CJK + emoji + newlines) is clamped to 60 code points.
	longInput := "  第一行\r\n" + strings.Repeat("🔥", 70)
	bLong := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRename{
			SessionRename: &corev1.SessionRenameAction{SessionId: "s-ren", Title: longInput},
		}}},
	})
	effs, cmds := decodeDispatchedCommands(t, bLong)
	if len(cmds) != 1 || cmds[0].GetRenameSession() == nil {
		t.Fatalf("expected RenameSession command, got %d", len(cmds))
	}
	gotTitle := cmds[0].GetRenameSession().Title
	if gotRunes := len([]rune(gotTitle)); gotRunes != 60 {
		t.Fatalf("expected 60 runes, got %d (%q)", gotRunes, gotTitle)
	}
	if strings.ContainsAny(gotTitle, "\r\n") {
		t.Fatalf("expected newlines collapsed, got %q", gotTitle)
	}
	settleCommandOK(c, 1_791_078_061_200, effs[0], &v1.CommandResult{Outcome: "executed"})
	vm2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ren"}}})
	if vm2.GetSession().GetActions().GetRename().GetSucceededSeq() != 2 {
		t.Fatalf("expected succeeded_seq=2 after settled rename, got %d", vm2.GetSession().GetActions().GetRename().GetSucceededSeq())
	}
}

func TestSessionSetModelEffortFallbackAndFolding(t *testing.T) {
	models := []*v1.ModelInfo{
		{Slug: "m1", DisplayName: "Model 1", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
		{Slug: "m2", DisplayName: "Model 2", Efforts: []string{"medium", "max"}, DefaultEffort: "max"},
		{Slug: "m3", DisplayName: "Model 3", Efforts: nil, DefaultEffort: ""},
		{Slug: "m4", DisplayName: "Model 4", Efforts: []string{"low", "high"}, DefaultEffort: "low"},
		{Slug: "m5", DisplayName: "Model 5", Efforts: []string{"low", "high"}, DefaultEffort: "high"},
		{Slug: "m6", DisplayName: "Model 6", Efforts: []string{"low", "high"}, DefaultEffort: "high"},
		{Slug: "m7", DisplayName: "Model 7", Efforts: []string{"low", "high"}, DefaultEffort: "high"},
	}
	sess := testrelay.DemoSession("s-mod", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
		Id:     "s-mod",
		Cwd:    "/Users/me/proj",
		Agent:  v1.Agent_AGENT_CLAUDE,
		Model:  "m7",
		Effort: "high",
	}, nil)
	c := makeSemanticTestCore(t, sess, models)

	// Verify folded model list (>6 -> first 3 + selected m7).
	vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-mod"}}})
	acts := vm.GetSession().GetActions()
	if !acts.HasMoreModels {
		t.Fatalf("expected has_more_models=true for 7 models")
	}
	var foldedSlugs []string
	for _, mc := range acts.FoldedModelChoices {
		foldedSlugs = append(foldedSlugs, mc.Slug)
	}
	wantFolded := []string{"m1", "m2", "m3", "m7"}
	if !slices.Equal(foldedSlugs, wantFolded) {
		t.Fatalf("folded slugs = %v, want %v", foldedSlugs, wantFolded)
	}

	// Table-driven effort fallback tests when effort=="" in SessionSetModelAction:
	cases := []struct {
		name       string
		model      string
		effortIn   string
		wantEffort string
	}{
		{name: "keep_supported_current", model: "m1", effortIn: "", wantEffort: "high"},
		{name: "fallback_to_default", model: "m2", effortIn: "", wantEffort: "max"},
		{name: "no_efforts_empty", model: "m3", effortIn: "", wantEffort: ""},
		{name: "explicit_effort_honored", model: "m2", effortIn: "medium", wantEffort: "medium"},
	}
	now := int64(1_791_078_062_000)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := c.Dispatch(&corev1.Event{
				NowMs: now,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetModel{
					SessionSetModel: &corev1.SessionSetModelAction{
						SessionId: "s-mod",
						Model:     tc.model,
						Effort:    tc.effortIn,
					},
				}}},
			})
			effs, cmds := decodeDispatchedCommands(t, b)
			if len(cmds) != 1 || cmds[0].GetSetModel() == nil {
				t.Fatalf("expected SetModel command, got %d", len(cmds))
			}
			if got := cmds[0].GetSetModel().Effort; got != tc.wantEffort {
				t.Fatalf("SetModel.Effort = %q, want %q", got, tc.wantEffort)
			}
			now += 100
			settleCommandOK(c, now, effs[0], &v1.CommandResult{Outcome: "executed"})
			now += 100
		})
	}
}

func TestSessionMultiStepQuestionAndRetrySemantics(t *testing.T) {
	sess := testrelay.DemoSession("s-q", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{
			Id:    "s-q",
			Cwd:   "/Users/me/proj",
			Agent: v1.Agent_AGENT_CLAUDE,
		},
		&v1.LiveSnapshot{
			Actions: []*v1.Event{
				{
					Seq: 42,
					Kind: &v1.Event_QuestionAsked{
						QuestionAsked: &v1.QuestionAsked{
							QuestionId: "q-1",
							Questions: []*v1.Question{
								{
									Header:      "Step 1",
									Text:        "Pick many",
									MultiSelect: true,
									Options: []*v1.QuestionOption{
										{Label: "Alpha"},
										{Label: "Beta"},
										{Label: "Gamma"},
									},
								},
								{
									Header: "Step 2",
									Text:   "Pick one",
									Options: []*v1.QuestionOption{
										{Label: "Yes"},
										{Label: "No"},
									},
								},
							},
						},
					},
				},
			},
		},
	)
	c := makeSemanticTestCore(t, sess, nil)

	// Toggle options 3 and 1 -> sorted [1, 3].
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionToggleQuestionOption{
			SessionToggleQuestionOption: &corev1.SessionToggleQuestionOptionAction{SessionId: "s-q", QuestionId: "q-1", OptionNum: 3},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_010,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionToggleQuestionOption{
			SessionToggleQuestionOption: &corev1.SessionToggleQuestionOptionAction{SessionId: "s-q", QuestionId: "q-1", OptionNum: 1},
		}}},
	})
	vm0, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-q"}}})
	qDock0 := vm0.GetSession().GetDock().GetQuestion()
	if !slices.Equal(qDock0.DraftedOptionNums, []int32{1, 3}) || !qDock0.CanSubmitMulti || qDock0.IsLastStep {
		t.Fatalf("unexpected multi draft state: drafted=%v canSubmit=%v isLast=%v", qDock0.DraftedOptionNums, qDock0.CanSubmitMulti, qDock0.IsLastStep)
	}

	// Submit step 0 (using drafted options) -> does NOT advance index yet!
	b1 := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_050,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{
			SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{SessionId: "s-q", QuestionId: "q-1"},
		}}},
	})
	effs1, cmds1 := decodeDispatchedCommands(t, b1)
	if len(cmds1) != 1 || cmds1[0].GetAnswerQuestion() == nil {
		t.Fatalf("expected AnswerQuestion cmd")
	}
	aq1 := cmds1[0].GetAnswerQuestion()
	if !slices.Equal(aq1.Options, []int32{1, 3}) || aq1.ObservedEventSeq != 42 {
		t.Fatalf("unexpected AnswerQuestion payload: options=%v seq=%d", aq1.Options, aq1.ObservedEventSeq)
	}
	vmMid, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-q"}}})
	if vmMid.GetSession().GetDock().GetQuestion().ActiveIndex != 0 {
		t.Fatalf("must not advance active_index before settle")
	}

	// Fail (not forwarded) -> still index 0; retry allocates NEW request_id.
	settleCommandFailed(c, 1_791_078_061_100, effs1[0], "failed_precondition")
	bRetryFail := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRetryCommand{
			SessionRetryCommand: &corev1.SessionRetryCommandAction{
				SessionId: "s-q",
				SlotKey:   "question:s-q:q-1#0",
			},
		}}},
	})
	effs2, _ := decodeDispatchedCommands(t, bRetryFail)
	if len(effs2) != 1 || effs2[0].RequestId == effs1[0].RequestId {
		t.Fatalf("FAILED retry should allocate a new request_id (prev=%s next=%v)", effs1[0].RequestId, effs2)
	}

	// Unknown outcome -> retry reuses SAME request_id!
	settleCommandUnknown(c, 1_791_078_061_300, effs2[0])
	bRetryUnk := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_400,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRetryCommand{
			SessionRetryCommand: &corev1.SessionRetryCommandAction{
				SessionId: "s-q",
				SlotKey:   "question:s-q:q-1#0",
			},
		}}},
	})
	effs3, _ := decodeDispatchedCommands(t, bRetryUnk)
	if len(effs3) != 1 || effs3[0].RequestId != effs2[0].RequestId {
		t.Fatalf("UNKNOWN retry must reuse same request_id (want=%s got=%v)", effs2[0].RequestId, effs3)
	}

	// Settle OK -> NOW advances to step 1 (is_last_step=true)!
	settleCommandOK(c, 1_791_078_061_500, effs3[0], &v1.CommandResult{Outcome: "executed"})
	vmStep1, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-q"}}})
	qDock1 := vmStep1.GetSession().GetDock().GetQuestion()
	if qDock1.ActiveIndex != 1 || !qDock1.IsLastStep || qDock1.Answered {
		t.Fatalf("expected active_index=1 & is_last_step=true & answered=false after step 0 settle, got idx=%d last=%v answered=%v", qDock1.ActiveIndex, qDock1.IsLastStep, qDock1.Answered)
	}

	// Submit last step (step 1) and settle OK BEFORE QuestionAnswered removes the question from projection.
	// Must stay on last step with is_last_step=true, answered=true, and succeeded_seq incremented — never wrap back to step 0!
	bLast := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_600,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{
			SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{
				SessionId:  "s-q",
				QuestionId: "q-1",
				OptionNum:  1,
			},
		}}},
	})
	effsLast, cmdsLast := decodeDispatchedCommands(t, bLast)
	if len(effsLast) != 1 || len(cmdsLast) != 1 || cmdsLast[0].GetAnswerQuestion() == nil {
		t.Fatalf("expected AnswerQuestion cmd for step 1")
	}
	settleCommandOK(c, 1_791_078_061_700, effsLast[0], &v1.CommandResult{Outcome: "executed"})

	vmAfterLast, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-q"}}})
	qDockAfterLast := vmAfterLast.GetSession().GetDock().GetQuestion()
	if qDockAfterLast == nil {
		t.Fatalf("expected question dock still visible before projection removes q-1")
	}
	if qDockAfterLast.ActiveIndex != 1 || !qDockAfterLast.IsLastStep || !qDockAfterLast.Answered {
		t.Fatalf("last step after settle must stay on index 1 with is_last_step=true & answered=true, got idx=%d last=%v answered=%v",
			qDockAfterLast.ActiveIndex, qDockAfterLast.IsLastStep, qDockAfterLast.Answered)
	}
	if qDockAfterLast.GetAnsweredText().GetKey() != text.KeyDockQuestionAnswered {
		t.Fatalf("expected answered_text key %q, got %+v", text.KeyDockQuestionAnswered, qDockAfterLast.GetAnsweredText())
	}
	if vmAfterLast.GetSession().GetDock().GetCommand().GetSucceededSeq() < 1 {
		t.Fatalf("expected last step command succeeded_seq >= 1, got %d", vmAfterLast.GetSession().GetDock().GetCommand().GetSucceededSeq())
	}
	// Further clicks/submits while answered must be ignored.
	bDup := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_800,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{
			SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{
				SessionId:  "s-q",
				QuestionId: "q-1",
				OptionNum:  2,
			},
		}}},
	})
	if effsDup, _ := decodeDispatchedCommands(t, bDup); len(effsDup) != 0 {
		t.Fatalf("expected no command dispatched after last step already answered, got %d", len(effsDup))
	}
}

func TestSessionApprovalExternalResolutionByOrigin(t *testing.T) {
	cases := []struct {
		name        string
		origin      *v1.Origin
		wantOutcome corev1.ResolutionOutcome
		wantTextKey string
		wantNotice  bool
	}{
		{
			name:        "other_client",
			origin:      &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_CLIENT, DeviceId: "dev-other"},
			wantOutcome: corev1.ResolutionOutcome_RESOLUTION_OUTCOME_OTHER_CLIENT,
			wantTextKey: text.KeyApprovalHandledOtherDevice,
			wantNotice:  true,
		},
		{
			name:        "terminal_local",
			origin:      &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_LOCAL},
			wantOutcome: corev1.ResolutionOutcome_RESOLUTION_OUTCOME_TERMINAL,
			wantTextKey: text.KeyApprovalHandledInTerminal,
			wantNotice:  true,
		},
		{
			name:        "system_neutral_handled",
			origin:      &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_SYSTEM},
			wantOutcome: corev1.ResolutionOutcome_RESOLUTION_OUTCOME_SYSTEM,
			wantTextKey: text.KeyApprovalHandled,
			wantNotice:  true,
		},
		{
			name:        "unspecified_no_external_banner",
			origin:      &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_UNSPECIFIED},
			wantOutcome: corev1.ResolutionOutcome_RESOLUTION_OUTCOME_UNSPECIFIED,
			wantNotice:  false,
		},
		{
			name:        "this_client_no_external_banner",
			origin:      &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_CLIENT, DeviceId: "dev-1"},
			wantOutcome: corev1.ResolutionOutcome_RESOLUTION_OUTCOME_UNSPECIFIED,
			wantNotice:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := testrelay.DemoSession("s-ap", "m-on", 1, 1_791_078_060_000, 0, &v1.Session{
				Id:    "s-ap",
				Cwd:   "/Users/me/proj",
				Agent: v1.Agent_AGENT_CLAUDE,
			}, nil)
			c := makeSemanticTestCore(t, sess, nil)
			// Watch session and load initial event with pending approval.
			c.Dispatch(&corev1.Event{
				NowMs:  1_791_078_060_100,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-ap", Watched: true}}}},
			})
			c.Dispatch(&corev1.Event{
				NowMs: 1_791_078_060_110,
				Domain: testrelay.DemoEventsEvent("s-ap", &v1.Event{
					Seq: 1,
					Kind: &v1.Event_ApprovalRequested{
						ApprovalRequested: &v1.ApprovalRequested{
							ApprovalId: "ap-1",
							Command:    "rm -rf build",
						},
					},
				}),
			})

			// User opens deny form (no wall clock needed!).
			c.Dispatch(&corev1.Event{
				NowMs: 1_791_078_060_200,
				Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionApprovalUi{
					SessionApprovalUi: &corev1.SessionApprovalUiAction{
						SessionId:   "s-ap",
						ApprovalId:  "ap-1",
						DenyingOpen: boolPtr(true),
					},
				}}},
			})

			// Event arrives resolving approval with tc.origin.
			evBatch := c.Dispatch(&corev1.Event{
				NowMs: 1_791_078_060_300,
				Domain: testrelay.DemoEventsEvent("s-ap", &v1.Event{
					Seq:    2,
					Origin: tc.origin,
					Kind: &v1.Event_ApprovalResolved{
						ApprovalResolved: &v1.ApprovalResolved{
							ApprovalId: "ap-1",
							Decision:   v1.ApprovalDecision_APPROVAL_DECISION_ALLOW,
						},
					},
				}),
			})

			vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ap"}}})
			ext := vm.GetSession().GetDock().GetExternalResolution()
			if !tc.wantNotice {
				if ext != nil {
					t.Fatalf("expected no external_resolution, got %+v", ext)
				}
				return
			}
			if ext == nil || ext.Outcome != tc.wantOutcome || ext.GetText().GetKey() != tc.wantTextKey {
				t.Fatalf("unexpected external_resolution: %+v", ext)
			}
			tmr := findUITransientTimer(evBatch, "session-ext:s-ap")
			if tmr == nil || tmr.DelayMs != 1200 {
				t.Fatalf("expected 1200ms TIMER_KIND_UI_TRANSIENT, got %+v", tmr)
			}

			// Firing the timer clears the external notice.
			c.Dispatch(&corev1.Event{
				NowMs: 1_791_078_061_500,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
					TimerFired: &corev1.TimerFiredEvent{
						TimerId: tmr.TimerId,
						Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
						Key:     tmr.Key,
					},
				}}},
			})
			vmAfter, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ap"}}})
			if vmAfter.GetSession().GetDock().GetExternalResolution() != nil {
				t.Fatalf("expected external_resolution cleared after timer")
			}
		})
	}
}

func TestHomeQuestionFocusLifecycleAndRetry(t *testing.T) {
	sessMeta := &v1.Session{
		Id:    "s-hq",
		Cwd:   "/Users/me/proj",
		Agent: v1.Agent_AGENT_CLAUDE,
	}
	sess := testrelay.DemoSession("s-hq", "m-on", 0, 1_791_078_060_000, 0, sessMeta, &v1.LiveSnapshot{
		Actions: []*v1.Event{
			{
				Seq: 77,
				Kind: &v1.Event_QuestionAsked{
					QuestionAsked: &v1.QuestionAsked{
						QuestionId: "hq-1",
						Questions: []*v1.Question{
							{
								Header: "Deploy",
								Text:   "Ship now?",
								Options: []*v1.QuestionOption{
									{Label: "Yes (Recommended)"},
									{Label: "Later"},
								},
							},
						},
					},
				},
			},
		},
	})
	c := makeSemanticTestCore(t, sess, nil)

	// Home renders inline question card in IDLE phase without watchSession.
	h0, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	q0 := h0.GetHome().GetTopAttentionQuestion()
	if q0 == nil || q0.QuestionId != "hq-1" || q0.Phase != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_IDLE {
		t.Fatalf("expected IDLE HomeQuestionCardView, got %+v", q0)
	}

	// Answer option 1 from Home.
	bAns := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeAnswerQuestion{
			HomeAnswerQuestion: &corev1.HomeAnswerQuestionAction{
				SessionId:  "s-hq",
				QuestionId: "hq-1",
				OptionNum:  1,
			},
		}}},
	})
	effs, cmds := decodeDispatchedCommands(t, bAns)
	if len(cmds) != 1 || cmds[0].GetAnswerQuestion().GetOption() != 1 || cmds[0].GetAnswerQuestion().GetObservedEventSeq() != 77 {
		t.Fatalf("unexpected HomeAnswerQuestion command: %+v", cmds)
	}

	hSub, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	if hSub.GetHome().GetTopAttentionQuestion().GetPhase() != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_SUBMITTING ||
		hSub.GetHome().GetTopAttentionQuestion().GetPickedOptionNum() != 1 {
		t.Fatalf("expected SUBMITTING phase with picked=1, got %+v", hSub.GetHome().GetTopAttentionQuestion())
	}

	// Fail -> FAILED phase -> HomeRetryAttention retries and succeeds -> RESOLVED_THIS_CLIENT + 900ms hold timer.
	settleCommandFailed(c, 1_791_078_061_100, effs[0], "failed_precondition")
	hFail, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	if hFail.GetHome().GetTopAttentionQuestion().GetPhase() != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_FAILED {
		t.Fatalf("expected FAILED phase, got %v", hFail.GetHome().GetTopAttentionQuestion().GetPhase())
	}

	bRetry := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_200,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeRetryAttention{
			HomeRetryAttention: &corev1.HomeRetryAttentionAction{SessionId: "s-hq", ItemId: "hq-1"},
		}}},
	})
	effsRetry, _ := decodeDispatchedCommands(t, bRetry)
	if len(effsRetry) != 1 {
		t.Fatalf("expected 1 retry command, got %d", len(effsRetry))
	}
	bOK := settleCommandOK(c, 1_791_078_061_300, effsRetry[0], &v1.CommandResult{Outcome: "executed"})
	tmr := findUITransientTimer(bOK, homeFocusHoldKey(screens.HomeFocusQuestion, "s-hq", "hq-1"))
	if tmr == nil || tmr.DelayMs != 900 {
		t.Fatalf("expected 900ms home-focus-hold timer, got %+v", tmr)
	}

	// Even if session updates to remove pending question, Home holds RESOLVED_THIS_CLIENT card for 900ms.
	c.Dispatch(&corev1.Event{
		NowMs:  1_791_078_061_350,
		Domain: testrelay.DemoSessionEvent(testrelay.DemoSession("s-hq", "m-on", 78, 1_791_078_061_350, 0, sessMeta, &v1.LiveSnapshot{})),
	})
	hHeld, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	qHeld := hHeld.GetHome().GetTopAttentionQuestion()
	if qHeld == nil || qHeld.Phase != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT ||
		qHeld.GetResolutionText().GetKey() != text.KeyHomeQuestionAnsweredLine {
		t.Fatalf("expected held RESOLVED_THIS_CLIENT card, got %+v", qHeld)
	}

	// Timer expires -> card clears!
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_062_250,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: tmr.TimerId,
				Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
				Key:     tmr.Key,
			},
		}}},
	})
	hGone, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	if hGone.GetHome().GetTopAttentionQuestion() != nil {
		t.Fatalf("expected Home question card cleared after 900ms hold timer")
	}
}

// Guards against unlocking opposite Allow/Deny actions or allocating a new request ID when a Home
// top-card approval fails or returns UNKNOWN before retry.
func TestHomeApprovalFailureAndUnknownLockOppositeAndRetrySameID(t *testing.T) {
	makeApprovalCore := func() *Core {
		sessMeta := &v1.Session{
			Id:    "s-ha",
			Cwd:   "/Users/me/proj",
			Agent: v1.Agent_AGENT_CODEX,
		}
		sess := testrelay.DemoSession("s-ha", "m-on", 0, 1_791_078_060_000, 0, sessMeta, &v1.LiveSnapshot{
			Actions: []*v1.Event{
				{
					Seq: 12,
					Kind: &v1.Event_ApprovalRequested{
						ApprovalRequested: &v1.ApprovalRequested{
							ApprovalId: "ap-1",
							Command:    "rm -rf gen/remoteagent",
						},
					},
				},
			},
		})
		return makeSemanticTestCore(t, sess, nil)
	}

	viewTopApproval := func(c *Core) *corev1.AttentionCardView {
		t.Helper()
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
		if err != nil {
			t.Fatal(err)
		}
		return vm.GetHome().GetTopAttentionCard()
	}

	t.Run("UnknownLocksCardAndRetriesSameChoiceWithSameRequestID", func(t *testing.T) {
		c := makeApprovalCore()
		card0 := viewTopApproval(c)
		if card0 == nil || card0.ApprovalId != "ap-1" || card0.Phase != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_IDLE || card0.Locked {
			t.Fatalf("expected unlocked IDLE top approval card, got %+v", card0)
		}

		// Measure Home approval card (fits without overflow) before allowing.
		reportApprovalLayoutSeq(c, 1_791_078_060_990, "s-ha", "ap-1", testSurfaceHome, card0.GetActions().GetBodyVersion(), true, false, true, nil, 1)

		// Allow from Home top card -> SUBMITTING and Locked.
		bAllow := c.Dispatch(&corev1.Event{
			NowMs: 1_791_078_061_000,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeResolveApproval{
				HomeResolveApproval: &corev1.HomeResolveApprovalAction{
					SessionId:  "s-ha",
					ApprovalId: "ap-1",
					Allow:      true,
				},
			}}},
		})
		effs1, cmds1 := decodeDispatchedCommands(t, bAllow)
		if len(effs1) != 1 || len(cmds1) != 1 || !cmds1[0].GetResolveApproval().GetAllow() {
			t.Fatalf("expected 1 ResolveApproval(Allow=true), got %+v", cmds1)
		}
		cardSub := viewTopApproval(c)
		if cardSub.Phase != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_SUBMITTING || !cardSub.Locked {
			t.Fatalf("expected SUBMITTING locked card, got phase=%v locked=%v", cardSub.Phase, cardSub.Locked)
		}

		// Settle UNKNOWN -> FAILED phase + Locked + Frozen + CanRetry (no opposite Allow/Deny choices exposed).
		settleCommandUnknown(c, 1_791_078_061_100, effs1[0])
		cardUnk := viewTopApproval(c)
		if cardUnk.Phase != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_FAILED || !cardUnk.Locked ||
			!cardUnk.GetCommand().GetFrozen() || !cardUnk.GetCommand().GetCanRetry() ||
			cardUnk.GetCommand().GetStatus() != corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN {
			t.Fatalf("expected FAILED locked frozen retryable card on UNKNOWN, got phase=%v locked=%v cmd=%+v", cardUnk.Phase, cardUnk.Locked, cardUnk.GetCommand())
		}

		// HomeRetryAttention replays the exact same Allow=true choice under the exact same request ID.
		bRetry := c.Dispatch(&corev1.Event{
			NowMs: 1_791_078_061_200,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeRetryAttention{
				HomeRetryAttention: &corev1.HomeRetryAttentionAction{SessionId: "s-ha", ItemId: "ap-1"},
			}}},
		})
		effs2, cmds2 := decodeDispatchedCommands(t, bRetry)
		if len(effs2) != 1 || len(cmds2) != 1 || effs2[0].RequestId != effs1[0].RequestId || !cmds2[0].GetResolveApproval().GetAllow() {
			t.Fatalf("retry must reuse reqID=%q and Allow=true, got effs=%+v cmds=%+v", effs1[0].RequestId, effs2, cmds2)
		}

		bOK := settleCommandOK(c, 1_791_078_061_300, effs2[0], &v1.CommandResult{Outcome: "executed"})
		if tmr := findUITransientTimer(bOK, homeFocusHoldKey(screens.HomeFocusApproval, "s-ha", "ap-1")); tmr == nil || tmr.DelayMs != 900 {
			t.Fatalf("expected 900ms approval hold timer after retry succeeded, got %+v", tmr)
		}
		if cardDone := viewTopApproval(c); cardDone == nil || cardDone.Phase != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT {
			t.Fatalf("expected RESOLVED_THIS_CLIENT after retry succeeded, got %+v", cardDone)
		}
	})

	t.Run("DefiniteFailureStaysInFailedPhaseAndRetriesSameChoice", func(t *testing.T) {
		c := makeApprovalCore()
		card0 := viewTopApproval(c)
		reportApprovalLayoutSeq(c, 1_791_078_060_990, "s-ha", "ap-1", testSurfaceHome, card0.GetActions().GetBodyVersion(), true, false, true, nil, 1)
		bAllow := c.Dispatch(&corev1.Event{
			NowMs: 1_791_078_061_000,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeResolveApproval{
				HomeResolveApproval: &corev1.HomeResolveApprovalAction{
					SessionId:  "s-ha",
					ApprovalId: "ap-1",
					Allow:      true,
				},
			}}},
		})
		effs1, _ := decodeDispatchedCommands(t, bAllow)
		if len(effs1) != 1 {
			t.Fatalf("expected 1 ResolveApproval, got %d", len(effs1))
		}

		// Settle definite failure -> FAILED phase keeps card locked to retrying the same decision.
		settleCommandFailed(c, 1_791_078_061_100, effs1[0], "unavailable")
		cardFail := viewTopApproval(c)
		if cardFail.Phase != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_FAILED ||
			cardFail.GetCommand().GetFrozen() || !cardFail.GetCommand().GetCanRetry() ||
			cardFail.GetCommand().GetStatus() != corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED {
			t.Fatalf("expected FAILED retryable non-frozen card on definite error, got phase=%v cmd=%+v", cardFail.Phase, cardFail.GetCommand())
		}

		bRetry := c.Dispatch(&corev1.Event{
			NowMs: 1_791_078_061_200,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeRetryAttention{
				HomeRetryAttention: &corev1.HomeRetryAttentionAction{SessionId: "s-ha", ItemId: "ap-1"},
			}}},
		})
		effs2, cmds2 := decodeDispatchedCommands(t, bRetry)
		if len(effs2) != 1 || len(cmds2) != 1 || !cmds2[0].GetResolveApproval().GetAllow() {
			t.Fatalf("definite failure retry must replay Allow=true, got effs=%+v cmds=%+v", effs2, cmds2)
		}
	})
}

func TestSessionFrozenDenyReasonChangeAutoAbandons(t *testing.T) {
	sess := testrelay.DemoSession("s-deny", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{Id: "s-deny", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_CLAUDE},
		&v1.LiveSnapshot{
			Actions: []*v1.Event{
				{
					Seq: 5,
					Kind: &v1.Event_ApprovalRequested{
						ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "ap-d", Command: "sudo reboot"},
					},
				},
			},
		},
	)
	c := makeSemanticTestCore(t, sess, nil)
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionApprovalUi{
			SessionApprovalUi: &corev1.SessionApprovalUiAction{SessionId: "s-deny", ApprovalId: "ap-d", DenyingOpen: boolPtr(true)},
		}}},
	})
	b1 := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_010,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionResolveApproval{
			SessionResolveApproval: &corev1.SessionResolveApprovalAction{
				SessionId:  "s-deny",
				ApprovalId: "ap-d",
				Allow:      false,
				DenyReason: "  first reason  ",
			},
		}}},
	})
	effs1, cmds1 := decodeDispatchedCommands(t, b1)
	if len(cmds1) != 1 || cmds1[0].GetResolveApproval().GetMessage() != "first reason" {
		t.Fatalf("expected trimmed deny reason 'first reason', got %+v", cmds1)
	}
	settleCommandUnknown(c, 1_791_078_061_100, effs1[0])

	// Deny form must stay held open during failed/unknown deny.
	vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-deny"}}})
	if !vm.GetSession().GetDock().GetApproval().GetDockActions().GetShowDenyForm() {
		t.Fatalf("expected dock_actions.show_deny_form=true on failed deny, got %+v", vm.GetSession().GetDock().GetApproval().GetDockActions())
	}

	// Submitting a different deny reason auto-abandons old frozen attempt and allocates new request_id.
	b2 := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionResolveApproval{
			SessionResolveApproval: &corev1.SessionResolveApprovalAction{
				SessionId:  "s-deny",
				ApprovalId: "ap-d",
				Allow:      false,
				DenyReason: "second reason",
			},
		}}},
	})
	effs2, cmds2 := decodeDispatchedCommands(t, b2)
	if len(effs2) != 1 || effs2[0].RequestId == effs1[0].RequestId || cmds2[0].GetResolveApproval().GetMessage() != "second reason" {
		t.Fatalf("expected fresh request_id with updated deny reason, prev=%s got=%+v", effs1[0].RequestId, effs2)
	}
}

func TestSessionFrozenSlotPayloadChangesAndExpiry(t *testing.T) {
	sess := testrelay.DemoSession("s-frz", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{
			Id:    "s-frz",
			Cwd:   "/Users/me/proj",
			Agent: v1.Agent_AGENT_CLAUDE,
			Title: "Original",
			Model: "claude-haiku-4-5",
			Mode:  v1.ApprovalMode_APPROVAL_MODE_ASK,
		},
		&v1.LiveSnapshot{},
	)
	models := []*v1.ModelInfo{
		{Slug: "claude-haiku-4-5", DisplayName: "Haiku 4.5"},
		{Slug: "claude-opus-4-6", DisplayName: "Opus 4.6", Efforts: []string{"medium", "high"}, DefaultEffort: "medium"},
		{Slug: "claude-sonnet-4-6", DisplayName: "Sonnet 4.6", Efforts: []string{"medium", "high"}, DefaultEffort: "high"},
	}
	c := makeSemanticTestCore(t, sess, models)

	// 1) SetModel A -> UNKNOWN (frozen) -> same payload A reuses request_id; different payload B abandons A & allocates new request_id.
	bModA := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetModel{
			SessionSetModel: &corev1.SessionSetModelAction{SessionId: "s-frz", Model: "claude-opus-4-6"},
		}}},
	})
	effsA, cmdsA := decodeDispatchedCommands(t, bModA)
	if len(effsA) != 1 || cmdsA[0].GetSetModel().GetModel() != "claude-opus-4-6" {
		t.Fatalf("expected SetModel Opus, got %+v", cmdsA)
	}
	settleCommandUnknown(c, 1_791_078_061_100, effsA[0])

	// Re-submitting identical model A replays frozen attempt with the SAME request_id.
	bModARetry := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetModel{
			SessionSetModel: &corev1.SessionSetModelAction{SessionId: "s-frz", Model: "claude-opus-4-6"},
		}}},
	})
	effsARetry, cmdsARetry := decodeDispatchedCommands(t, bModARetry)
	if len(effsARetry) != 1 || effsARetry[0].RequestId != effsA[0].RequestId || cmdsARetry[0].GetSetModel().GetModel() != "claude-opus-4-6" {
		t.Fatalf("same model payload on frozen slot must replay same request_id; prev=%s got=%+v", effsA[0].RequestId, effsARetry)
	}
	settleCommandUnknown(c, 1_791_078_061_300, effsARetry[0])

	// Submitting DIFFERENT model B must abandon A and dispatch B with a NEW request_id!
	bModB := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_400,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetModel{
			SessionSetModel: &corev1.SessionSetModelAction{SessionId: "s-frz", Model: "claude-sonnet-4-6"},
		}}},
	})
	effsB, cmdsB := decodeDispatchedCommands(t, bModB)
	if len(effsB) != 1 || effsB[0].RequestId == effsA[0].RequestId || cmdsB[0].GetSetModel().GetModel() != "claude-sonnet-4-6" {
		t.Fatalf("different model payload on frozen slot must abandon & dispatch new request_id; prev=%s got=%+v cmds=%+v", effsA[0].RequestId, effsB, cmdsB)
	}
	vmModB, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-frz"}}})
	if vmModB.GetSession().GetActions().GetSetModel().GetSubmittedSummary().GetLiteral() != "Sonnet 4.6" {
		t.Fatalf("expected SubmittedSummary='Sonnet 4.6', got %+v", vmModB.GetSession().GetActions().GetSetModel().GetSubmittedSummary())
	}

	// Expire model B's frozen slot (settle UNKNOWN past RecoveryDeadlineMs = 360s).
	settleCommandUnknown(c, 1_791_078_061_500, effsB[0])
	// Retry after recovery deadline triggers Expired=true.
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_500_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRetryCommand{
			SessionRetryCommand: &corev1.SessionRetryCommandAction{SessionId: "s-frz", SlotKey: "set_model:s-frz"},
		}}},
	})
	vmExp, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-frz"}}})
	actExp := vmExp.GetSession().GetActions()
	if actExp.CanSwitchModel || actExp.GetModelFooterText() == nil || actExp.GetModelFooterText().GetKey() == text.KeySessionSwitchIdle {
		t.Fatalf("expired frozen set_model slot must set CanSwitchModel=false with blocked footer text, got can=%v footer=%+v",
			actExp.CanSwitchModel, actExp.GetModelFooterText())
	}
	bModAfterExp := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_500_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetModel{
			SessionSetModel: &corev1.SessionSetModelAction{SessionId: "s-frz", Model: "claude-opus-4-6"},
		}}},
	})
	if effs, _ := decodeDispatchedCommands(t, bModAfterExp); len(effs) != 0 {
		t.Fatalf("expired frozen set_model slot must reject new input until abandoned, got %d cmds", len(effs))
	}

	// 2) Rename frozen -> changing title abandons old frozen attempt and dispatches new title.
	bRenA := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_500_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRename{
			SessionRename: &corev1.SessionRenameAction{SessionId: "s-frz", Title: "Title A"},
		}}},
	})
	effsRenA, _ := decodeDispatchedCommands(t, bRenA)
	settleCommandUnknown(c, 1_791_078_500_300, effsRenA[0])
	bRenB := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_500_400,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRename{
			SessionRename: &corev1.SessionRenameAction{SessionId: "s-frz", Title: "Title B"},
		}}},
	})
	effsRenB, cmdsRenB := decodeDispatchedCommands(t, bRenB)
	if len(effsRenB) != 1 || effsRenB[0].RequestId == effsRenA[0].RequestId || cmdsRenB[0].GetRenameSession().GetTitle() != "Title B" {
		t.Fatalf("different rename payload on frozen slot must abandon & send new request_id; prev=%s got=%+v", effsRenA[0].RequestId, effsRenB)
	}

	// 3) SetApprovalMode frozen -> changing mode abandons old frozen attempt and dispatches new mode.
	bModeA := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_500_500,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetApprovalMode{
			SessionSetApprovalMode: &corev1.SessionSetApprovalModeAction{SessionId: "s-frz", Mode: v1.ApprovalMode_APPROVAL_MODE_AUTO},
		}}},
	})
	effsModeA, _ := decodeDispatchedCommands(t, bModeA)
	settleCommandUnknown(c, 1_791_078_500_600, effsModeA[0])
	bModeB := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_500_700,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetApprovalMode{
			SessionSetApprovalMode: &corev1.SessionSetApprovalModeAction{SessionId: "s-frz", Mode: v1.ApprovalMode_APPROVAL_MODE_PLAN},
		}}},
	})
	effsModeB, cmdsModeB := decodeDispatchedCommands(t, bModeB)
	if len(effsModeB) != 1 || effsModeB[0].RequestId == effsModeA[0].RequestId || cmdsModeB[0].GetSetApprovalMode().GetMode() != v1.ApprovalMode_APPROVAL_MODE_PLAN {
		t.Fatalf("different mode payload on frozen slot must abandon & send new request_id; prev=%s got=%+v", effsModeA[0].RequestId, effsModeB)
	}

	// 4) Compact frozen and expired -> CanCompact=false with CompactBlockedReason, rejects dispatch.
	bCmp := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_500_800,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
			SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
				SessionId: "s-frz",
				Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_COMPACT,
			},
		}}},
	})
	effsCmp, _ := decodeDispatchedCommands(t, bCmp)
	settleCommandUnknown(c, 1_791_078_500_900, effsCmp[0])
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_900_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRetryCommand{
			SessionRetryCommand: &corev1.SessionRetryCommandAction{SessionId: "s-frz", SlotKey: "compact:s-frz"},
		}}},
	})
	vmCmpExp, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-frz"}}})
	if vmCmpExp.GetSession().GetActions().CanCompact ||
		vmCmpExp.GetSession().GetActions().GetCompactErrorText() != nil ||
		vmCmpExp.GetSession().GetActions().GetCompactNoteText() == nil {
		t.Fatalf("expired frozen compact slot must set CanCompact=false with plain CompactNoteText (not CompactErrorText), got can=%v note=%+v err=%+v",
			vmCmpExp.GetSession().GetActions().CanCompact,
			vmCmpExp.GetSession().GetActions().GetCompactNoteText(),
			vmCmpExp.GetSession().GetActions().GetCompactErrorText())
	}
	bCmpAfter := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_900_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
			SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
				SessionId: "s-frz",
				Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_COMPACT,
			},
		}}},
	})
	if effs, _ := decodeDispatchedCommands(t, bCmpAfter); len(effs) != 0 {
		t.Fatalf("expired frozen compact slot must reject dispatch, got %d cmds", len(effs))
	}
}

func TestHomeFocusStateMachineEdgeCases(t *testing.T) {
	// Case A + B: Deny approval on Home -> projection resolves THIS_CLIENT before settle ->
	// ResolutionText must be KeyApprovalDenied (not KeyApprovalAllowed), AND a late failed settlement
	// must NOT overwrite RESOLVED_THIS_CLIENT back to FAILED.
	// Case C: Stale 900ms timer from item 1 must NOT clear item 2's SUBMITTING focus.
	sess1Meta := &v1.Session{Id: "s-hf1", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_CLAUDE}
	sess1 := testrelay.DemoSession("s-hf1", "m-on", 0, 1_791_078_059_000, 0, sess1Meta, &v1.LiveSnapshot{
		Actions: []*v1.Event{
			{
				Seq: 1,
				Kind: &v1.Event_ApprovalRequested{
					ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "ap-1", Command: "rm -rf /tmp/x"},
				},
			},
		},
	})
	sess2 := testrelay.DemoSession("s-hf2", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{Id: "s-hf2", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_CLAUDE},
		&v1.LiveSnapshot{
			Actions: []*v1.Event{
				{
					Seq: 1,
					Kind: &v1.Event_ApprovalRequested{
						ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "ap-2", Command: "echo hi"},
					},
				},
			},
		},
	)
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("m-on", true, 0, &v1.MachineMeta{
			Hostname:        "DevBox",
			ProtocolVersion: sync.PeerVersion,
			Capabilities:    &v1.MachineCapabilities{ApprovalAlways: true},
		}),
	}, []*corev1.DemoSession{sess1, sess2})

	// Deny ap-1 from Home.
	bDeny := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeResolveApproval{
			HomeResolveApproval: &corev1.HomeResolveApprovalAction{
				SessionId:  "s-hf1",
				ApprovalId: "ap-1",
				Allow:      false,
				DenyReason: "unsafe",
			},
		}}},
	})
	effs1, _ := decodeDispatchedCommands(t, bDeny)
	if len(effs1) != 1 {
		t.Fatalf("expected 1 deny command, got %d", len(effs1))
	}

	// Projection resolves ap-1 (checkpoint clears pending approval) BEFORE CommandOutcome arrives.
	bRes := c.Dispatch(&corev1.Event{
		NowMs:  1_791_078_061_050,
		Domain: testrelay.DemoSessionEvent(testrelay.DemoSession("s-hf1", "m-on", 2, 1_791_078_061_050, 0, sess1Meta, &v1.LiveSnapshot{})),
	})
	tmr1 := findUITransientTimer(bRes, homeFocusHoldKey(screens.HomeFocusApproval, "s-hf1", "ap-1"))
	if tmr1 == nil {
		t.Fatalf("expected item-scoped hold timer for ap-1")
	}

	// Check ResolutionText is KeyApprovalDenied (NOT KeyApprovalAllowed).
	hAfterRes, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	top1 := hAfterRes.GetHome().GetTopAttentionCard()
	if top1 == nil || top1.Phase != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT ||
		top1.GetResolutionText().GetKey() != text.KeyApprovalDenied {
		t.Fatalf("expected RESOLVED_THIS_CLIENT with KeyApprovalDenied, got %+v", top1)
	}

	// Late failure settlement for ap-1 must NOT overwrite RESOLVED_THIS_CLIENT to FAILED!
	settleCommandFailed(c, 1_791_078_061_100, effs1[0], "failed_precondition")
	hAfterLateFail, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	if hAfterLateFail.GetHome().GetTopAttentionCard().GetPhase() != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT {
		t.Fatalf("late failure must not overwrite RESOLVED_THIS_CLIENT, got %v", hAfterLateFail.GetHome().GetTopAttentionCard().GetPhase())
	}

	// User starts submitting ap-2 on Home BEFORE ap-1's stale timer fires.
	// Measure ap-2 on Home first so the Core gate allows it.
	if snap2 := c.m.sync.SessionSnapshot("s-hf2"); snap2.Session != nil {
		ver2 := screens.ApprovalBodyVersion(snap2.Session.Pending.ApprovalCommand, snap2.Session.Pending.ApprovalDescription, snap2.Session.Pending.ApprovalSkeleton)
		reportApprovalLayoutSeq(c, 1_791_078_061_190, "s-hf2", "ap-2", testSurfaceHome, ver2, true, false, true, nil, 1)
	}
	bAllow2 := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_200,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeResolveApproval{
			HomeResolveApproval: &corev1.HomeResolveApprovalAction{
				SessionId:  "s-hf2",
				ApprovalId: "ap-2",
				Allow:      true,
			},
		}}},
	})
	if effs2, _ := decodeDispatchedCommands(t, bAllow2); len(effs2) != 1 {
		t.Fatalf("expected 1 allow command for ap-2, got %d", len(effs2))
	}

	// Now ap-1's stale timer fires -> must be ignored and keep ap-2 in SUBMITTING!
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_950,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: tmr1.TimerId,
				Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
				Key:     tmr1.Key,
			},
		}}},
	})
	if c.m.state.HomeFocus == nil || c.m.state.HomeFocus.ItemID != "ap-2" ||
		c.m.state.HomeFocus.Phase != corev1.HomeFocusPhase_HOME_FOCUS_PHASE_SUBMITTING {
		t.Fatalf("stale ap-1 timer must not clear ap-2 SUBMITTING focus, got %+v", c.m.state.HomeFocus)
	}

	// Case D: HomeResolveApproval / HomeAnswerQuestion on missing session or skeleton must NOT enter SUBMITTING.
	c.m.state.HomeFocus = nil
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_062_000,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeResolveApproval{
			HomeResolveApproval: &corev1.HomeResolveApprovalAction{
				SessionId:  "s-does-not-exist",
				ApprovalId: "ap-missing",
				Allow:      true,
			},
		}}},
	})
	if c.m.state.HomeFocus != nil {
		t.Fatalf("non-dispatched HomeResolveApproval must not set HomeFocus, got %+v", c.m.state.HomeFocus)
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_062_010,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeAnswerQuestion{
			HomeAnswerQuestion: &corev1.HomeAnswerQuestionAction{
				SessionId:  "s-does-not-exist",
				QuestionId: "q-missing",
				OptionNum:  1,
			},
		}}},
	})
	if c.m.state.HomeFocus != nil {
		t.Fatalf("non-dispatched HomeAnswerQuestion must not set HomeFocus, got %+v", c.m.state.HomeFocus)
	}
}

func TestSessionTrackingMapsStayBounded(t *testing.T) {
	sessMeta := &v1.Session{
		Id:    "s-bnd",
		Cwd:   "/Users/me/proj",
		Agent: v1.Agent_AGENT_CLAUDE,
		Title: "Initial",
	}
	sess := testrelay.DemoSession("s-bnd", "m-on", 0, 1_791_078_060_000, 0, sessMeta, nil)
	c := makeSemanticTestCore(t, sess, nil)
	// Provide plenty of entropy IDs for 30 messages + 30 approvals + 1 rename.
	extraIDs := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		extraIDs = append(extraIDs, "bnd-id-"+string(rune('a'+(i/26)%26))+string(rune('a'+i%26))+string(rune('0'+(i/676)%10)))
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_060_050,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{RandomIds: extraIDs},
		}}},
	})
	watchBatch := c.Dispatch(&corev1.Event{
		NowMs:  1_791_078_060_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-bnd", Watched: true}}}},
	})
	cacheOp := watchCacheReadOpID(watchBatch)
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_060_110,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s-bnd"},
		}}},
	})

	now := int64(1_791_078_061_000)
	var seq uint64 = 1

	// Send 30 messages and settle each OK.
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: "s-bnd"}
	c.Dispatch(&corev1.Event{
		NowMs:  now,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftOpen{DraftOpen: &corev1.DraftOpenAction{Scope: scope}}}},
	})
	for i := 0; i < 30; i++ {
		now += 10
		c.Dispatch(&corev1.Event{
			NowMs:  now,
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "msg"}}}},
		})
		b := c.Dispatch(&corev1.Event{
			NowMs: now,
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSendSession{
				DraftSendSession: &corev1.DraftSendSessionAction{
					SessionId: "s-bnd",
					Mode:      v1.SendMode_SEND_MODE_STEER,
				},
			}}},
		})
		effs, cmds := decodeDispatchedCommands(t, b)
		if len(effs) != 1 || cmds[0].GetSend() == nil {
			t.Fatalf("send %d: expected 1 send command, got %d", i, len(effs))
		}
		now += 10
		settleCommandOK(c, now, effs[0], &v1.CommandResult{Outcome: "executed"})
	}

	// Request, approve (without opening deny box), settle, and resolve 30 approvals.
	for i := 0; i < 30; i++ {
		aid := "ap-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		apEv := &v1.Event{
			Seq: seq,
			Kind: &v1.Event_ApprovalRequested{
				ApprovalRequested: &v1.ApprovalRequested{ApprovalId: aid, Command: "echo ok"},
			},
		}
		now += 10
		c.Dispatch(&corev1.Event{
			NowMs:  now,
			Domain: testrelay.DemoSessionEvent(testrelay.DemoSession("s-bnd", "m-on", seq, now, 0, sessMeta, &v1.LiveSnapshot{Actions: []*v1.Event{apEv}})),
		})
		c.Dispatch(&corev1.Event{
			NowMs:  now,
			Domain: testrelay.DemoEventsEvent("s-bnd", apEv),
		})
		seq++

		now += 10
		_, apView := sessionApprovalView(t, c, "s-bnd")
		reportApprovalLayoutSeq(c, now, "s-bnd", aid, testSurfaceDock, apView.GetDockActions().GetBodyVersion(), true, false, true, nil, seq)
		now += 10
		b := c.Dispatch(&corev1.Event{
			NowMs: now,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionResolveApproval{
				SessionResolveApproval: &corev1.SessionResolveApprovalAction{
					SessionId:  "s-bnd",
					ApprovalId: aid,
					Allow:      true,
				},
			}}},
		})
		effs, _ := decodeDispatchedCommands(t, b)
		if len(effs) != 1 {
			t.Fatalf("approval %d: expected 1 command, got %d", i, len(effs))
		}
		now += 10
		settleCommandOK(c, now, effs[0], &v1.CommandResult{Outcome: "executed"})

		now += 10
		c.Dispatch(&corev1.Event{
			NowMs:  now,
			Domain: testrelay.DemoSessionEvent(testrelay.DemoSession("s-bnd", "m-on", seq, now, 0, sessMeta, &v1.LiveSnapshot{})),
		})
		c.Dispatch(&corev1.Event{
			NowMs: now,
			Domain: testrelay.DemoEventsEvent("s-bnd", &v1.Event{
				Seq:    seq,
				Origin: &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_CLIENT, DeviceId: "dev-1"},
				Kind: &v1.Event_ApprovalResolved{
					ApprovalResolved: &v1.ApprovalResolved{
						ApprovalId: aid,
						Decision:   v1.ApprovalDecision_APPROVAL_DECISION_ALLOW,
					},
				},
			}),
		})
		seq++
	}

	ui := c.m.sessions.uiBySession["s-bnd"]
	if ui == nil {
		t.Fatalf("expected session UI state")
	}
	if len(ui.SlotSucceededSeq) != 0 {
		t.Fatalf("SlotSucceededSeq must not accumulate per-message/approval keys, got %v", ui.SlotSucceededSeq)
	}
	if len(ui.LocalResolvedRequestID) != 0 {
		t.Fatalf("LocalResolvedRequestID must be pruned after resolution, got %v", ui.LocalResolvedRequestID)
	}
	if len(ui.LocalSucceededItems) != 0 {
		t.Fatalf("LocalSucceededItems must be pruned after resolution, got %v", ui.LocalSucceededItems)
	}
	if len(ui.Commands) != 0 || len(c.m.sessions.slotMeta) != 0 {
		t.Fatalf("Commands/slotMeta must be empty after settlement, got cmds=%d meta=%d", len(ui.Commands), len(c.m.sessions.slotMeta))
	}

	// Fixed slot (rename) still increments SlotSucceededSeq as expected.
	bRen := c.Dispatch(&corev1.Event{
		NowMs: now + 10,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRename{
			SessionRename: &corev1.SessionRenameAction{SessionId: "s-bnd", Title: "Renamed"},
		}}},
	})
	effsRen, _ := decodeDispatchedCommands(t, bRen)
	settleCommandOK(c, now+20, effsRen[0], &v1.CommandResult{Outcome: "executed"})
	if ui.SlotSucceededSeq["rename:s-bnd"] != 1 {
		t.Fatalf("expected fixed rename slot succeeded_seq=1, got %v", ui.SlotSucceededSeq)
	}
}

func TestSessionQuestionSelectedOptionNums(t *testing.T) {
	sess := testrelay.DemoSession("s-sel", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{Id: "s-sel", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_CLAUDE},
		&v1.LiveSnapshot{
			Actions: []*v1.Event{
				{
					Seq: 10,
					Kind: &v1.Event_QuestionAsked{
						QuestionAsked: &v1.QuestionAsked{
							QuestionId: "q-sel",
							Questions: []*v1.Question{
								{
									Header:      "Features",
									Text:        "Pick features",
									MultiSelect: true,
									Options:     []*v1.QuestionOption{{Label: "A"}, {Label: "B"}, {Label: "C"}},
								},
								{
									Header: "Confirm",
									Text:   "Proceed?",
									Options: []*v1.QuestionOption{
										{Label: "Yes"},
										{Label: "No"},
									},
								},
							},
						},
					},
				},
			},
		},
	)
	c := makeSemanticTestCore(t, sess, nil)
	getSelected := func() []int32 {
		vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-sel"}}})
		return vm.GetSession().GetDock().GetQuestion().GetSelectedOptionNums()
	}

	// 1) Idle multi-select: empty -> tick 1 & 3 -> [1, 3].
	if got := getSelected(); len(got) != 0 {
		t.Fatalf("initial selected = %v, want empty", got)
	}
	c.Dispatch(&corev1.Event{NowMs: 1_791_078_061_000, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionToggleQuestionOption{SessionToggleQuestionOption: &corev1.SessionToggleQuestionOptionAction{SessionId: "s-sel", QuestionId: "q-sel", OptionNum: 1}}}}})
	c.Dispatch(&corev1.Event{NowMs: 1_791_078_061_010, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionToggleQuestionOption{SessionToggleQuestionOption: &corev1.SessionToggleQuestionOptionAction{SessionId: "s-sel", QuestionId: "q-sel", OptionNum: 3}}}}})
	if got := getSelected(); !slices.Equal(got, []int32{1, 3}) {
		t.Fatalf("drafted selected = %v, want [1 3]", got)
	}

	// 2) Submit -> busy -> selected stays [1, 3]; fail -> selected stays [1, 3].
	bSub := c.Dispatch(&corev1.Event{NowMs: 1_791_078_061_020, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{SessionId: "s-sel", QuestionId: "q-sel"}}}}})
	effs, _ := decodeDispatchedCommands(t, bSub)
	if got := getSelected(); !slices.Equal(got, []int32{1, 3}) {
		t.Fatalf("busy selected = %v, want [1 3]", got)
	}
	settleCommandFailed(c, 1_791_078_061_030, effs[0], "failed_precondition")
	if got := getSelected(); !slices.Equal(got, []int32{1, 3}) {
		t.Fatalf("failed selected = %v, want [1 3]", got)
	}

	// 3) Toggle after failure clears error & updates selected; unticking ALL yields empty (not stale submitted!).
	c.Dispatch(&corev1.Event{NowMs: 1_791_078_061_040, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionToggleQuestionOption{SessionToggleQuestionOption: &corev1.SessionToggleQuestionOptionAction{SessionId: "s-sel", QuestionId: "q-sel", OptionNum: 1}}}}})
	if got := getSelected(); !slices.Equal(got, []int32{3}) {
		t.Fatalf("after unticking 1, selected = %v, want [3]", got)
	}
	c.Dispatch(&corev1.Event{NowMs: 1_791_078_061_050, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionToggleQuestionOption{SessionToggleQuestionOption: &corev1.SessionToggleQuestionOptionAction{SessionId: "s-sel", QuestionId: "q-sel", OptionNum: 3}}}}})
	if got := getSelected(); len(got) != 0 {
		t.Fatalf("after unticking all post-failure, selected = %v, want empty", got)
	}

	// 4) Submit [2] -> UNKNOWN (frozen) -> selected = [2]; settle OK advances to single-select step 1.
	c.Dispatch(&corev1.Event{NowMs: 1_791_078_061_060, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionToggleQuestionOption{SessionToggleQuestionOption: &corev1.SessionToggleQuestionOptionAction{SessionId: "s-sel", QuestionId: "q-sel", OptionNum: 2}}}}})
	bSub2 := c.Dispatch(&corev1.Event{NowMs: 1_791_078_061_070, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{SessionId: "s-sel", QuestionId: "q-sel"}}}}})
	effs2, _ := decodeDispatchedCommands(t, bSub2)
	settleCommandUnknown(c, 1_791_078_061_080, effs2[0])
	if got := getSelected(); !slices.Equal(got, []int32{2}) {
		t.Fatalf("frozen multi selected = %v, want [2]", got)
	}
	bRetry := c.Dispatch(&corev1.Event{NowMs: 1_791_078_061_090, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRetryCommand{SessionRetryCommand: &corev1.SessionRetryCommandAction{SessionId: "s-sel", SlotKey: "question:s-sel:q-sel#0"}}}}})
	effsR, _ := decodeDispatchedCommands(t, bRetry)
	settleCommandOK(c, 1_791_078_061_100, effsR[0], &v1.CommandResult{Outcome: "executed"})

	// 5) Single-select step 1: idle -> empty; submit option 2 -> busy/failed -> [2].
	if got := getSelected(); len(got) != 0 {
		t.Fatalf("single-select idle selected = %v, want empty", got)
	}
	bSingle := c.Dispatch(&corev1.Event{NowMs: 1_791_078_061_110, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{SessionId: "s-sel", QuestionId: "q-sel", OptionNum: 2}}}}})
	effsS, _ := decodeDispatchedCommands(t, bSingle)
	if got := getSelected(); !slices.Equal(got, []int32{2}) {
		t.Fatalf("single-select busy selected = %v, want [2]", got)
	}
	settleCommandFailed(c, 1_791_078_061_120, effsS[0], "failed_precondition")
	if got := getSelected(); !slices.Equal(got, []int32{2}) {
		t.Fatalf("single-select failed selected = %v, want [2]", got)
	}
}

func TestSessionSimpleCommandGuardsAndRenameAutoTitleNoop(t *testing.T) {
	// 1) Idle session: INTERRUPT must be rejected (!CanInterrupt), COMPACT allowed.
	idleSess := testrelay.DemoSession("s-guard", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{
			Id:     "s-guard",
			Cwd:    "/Users/me/proj",
			Agent:  v1.Agent_AGENT_CLAUDE,
			Status: v1.SessionStatus_SESSION_STATUS_IDLE,
			// Title longer than 60 codepoints (TitleInput truncates to 60 codepoints).
			Title: strings.Repeat("a", 80),
		},
		&v1.LiveSnapshot{Running: false},
	)
	c := makeSemanticTestCore(t, idleSess, nil)
	bIntIdle := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
			SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
				SessionId: "s-guard",
				Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_INTERRUPT,
			},
		}}},
	})
	if effs, _ := decodeDispatchedCommands(t, bIntIdle); len(effs) != 0 {
		t.Fatalf("expected INTERRUPT rejected on idle session (!CanInterrupt), got %d cmds", len(effs))
	}

	// Saving the 60-codepoint capped auto-title unchanged must be a no-op (no RenameSession command)!
	bRenCap := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_050,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRename{
			SessionRename: &corev1.SessionRenameAction{
				SessionId: "s-guard",
				Title:     strings.Repeat("a", 60),
			},
		}}},
	})
	if effs, _ := decodeDispatchedCommands(t, bRenCap); len(effs) != 0 {
		t.Fatalf("saving 60-codepoint capped auto-title must be no-op, got %d cmds", len(effs))
	}

	// 2) Running session: COMPACT rejected (!CanCompact), INTERRUPT allowed.
	runSess := testrelay.DemoSession("s-run-g", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{
			Id:     "s-run-g",
			Cwd:    "/Users/me/proj",
			Agent:  v1.Agent_AGENT_CLAUDE,
			Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
		},
		&v1.LiveSnapshot{Running: true},
	)
	cRun := makeSemanticTestCore(t, runSess, nil)
	bCmpRun := cRun.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
			SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
				SessionId: "s-run-g",
				Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_COMPACT,
			},
		}}},
	})
	if effs, _ := decodeDispatchedCommands(t, bCmpRun); len(effs) != 0 {
		t.Fatalf("expected COMPACT rejected while running (!CanCompact), got %d cmds", len(effs))
	}

	// 3) Exited session: STOP rejected (!CanEnd).
	exitedSess := testrelay.DemoSession("s-exit-g", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{
			Id:     "s-exit-g",
			Cwd:    "/Users/me/proj",
			Agent:  v1.Agent_AGENT_CLAUDE,
			Status: v1.SessionStatus_SESSION_STATUS_EXITED,
		},
		nil,
	)
	cExit := makeSemanticTestCore(t, exitedSess, nil)
	bStopExit := cExit.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
			SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
				SessionId: "s-exit-g",
				Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_STOP,
			},
		}}},
	})
	if effs, _ := decodeDispatchedCommands(t, bStopExit); len(effs) != 0 {
		t.Fatalf("expected STOP rejected on exited session (!CanEnd), got %d cmds", len(effs))
	}
}

func TestQuestionOptionSummaryTextUsesI18nSeparatorAndFallback(t *testing.T) {
	sess := testrelay.DemoSession("s-qi18n", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{Id: "s-qi18n", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_CLAUDE},
		&v1.LiveSnapshot{
			Actions: []*v1.Event{
				{
					Seq: 3,
					Kind: &v1.Event_QuestionAsked{
						QuestionAsked: &v1.QuestionAsked{
							QuestionId: "q-i18n",
							Questions: []*v1.Question{
								{
									Header:      "Opt",
									Text:        "Pick",
									MultiSelect: true,
									Options:     []*v1.QuestionOption{{Label: "Alpha"}, {Label: ""}},
								},
							},
						},
					},
				},
			},
		},
	)
	c := makeSemanticTestCore(t, sess, nil)
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{
			SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{
				SessionId:  "s-qi18n",
				QuestionId: "q-i18n",
				OptionNums: []int32{1, 2},
			},
		}}},
	})
	vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-qi18n"}}})
	sum := vm.GetSession().GetDock().GetCommand().GetSubmittedSummary()
	if sum == nil || sum.SeparatorKey != text.KeyCommonListSeparator {
		t.Fatalf("expected i18n Join with KeyCommonListSeparator, got %+v", sum)
	}
	parts := sum.Join
	if len(parts) != 2 || parts[0].GetLiteral() != "Alpha" || parts[1].GetKey() != text.KeyDockOptionNumber {
		t.Fatalf("expected [Plain(Alpha), Msg(dock.option_number)], got %+v", parts)
	}
}

func TestSessionResolveApprovalPreservesExplicitObservedEventSeq(t *testing.T) {
	sess := testrelay.DemoSession("s-notif", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{Id: "s-notif", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_CODEX},
		&v1.LiveSnapshot{
			Actions: []*v1.Event{
				{
					Seq: 42,
					Kind: &v1.Event_ApprovalRequested{
						ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "ap-bg-1", Command: "rm -rf /tmp/foo"},
					},
				},
			},
		},
	)
	c := makeSemanticTestCore(t, sess, nil)

	// Stale explicit observed_event_seq (from an older push notification) must not be
	// overwritten by checkpoint seq and must fail preflight instead of dispatching.
	bStale := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionResolveApproval{
			SessionResolveApproval: &corev1.SessionResolveApprovalAction{
				SessionId:        "s-notif",
				ApprovalId:       "ap-bg-1",
				Allow:            false,
				ObservedEventSeq: 41,
			},
		}}},
	})
	if _, staleCmds := decodeDispatchedCommands(t, bStale); len(staleCmds) != 0 {
		t.Fatalf("expected stale observed_event_seq to fail preflight, got %+v", staleCmds)
	}

	// Matching explicit observed_event_seq dispatches with that exact seq preserved.
	b := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_010,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionResolveApproval{
			SessionResolveApproval: &corev1.SessionResolveApprovalAction{
				SessionId:        "s-notif",
				ApprovalId:       "ap-bg-1",
				Allow:            false,
				ObservedEventSeq: 42,
			},
		}}},
	})
	_, cmds := decodeDispatchedCommands(t, b)
	if len(cmds) != 1 || cmds[0].GetResolveApproval() == nil {
		t.Fatalf("expected 1 ResolveApproval command, got %+v", cmds)
	}
	ra := cmds[0].GetResolveApproval()
	if ra.ApprovalId != "ap-bg-1" || ra.Allow || ra.ObservedEventSeq != 42 {
		t.Fatalf("unexpected ResolveApproval payload: %+v", ra)
	}
}

func TestApprovalDeadlineSingleShotTimerLocksSessionAndHome(t *testing.T) {
	nowMs := int64(1_791_078_060_000)
	deadlineMs := nowMs + 45_000
	sess := testrelay.DemoSession("s-dl", "m-on", 0, nowMs, 0,
		&v1.Session{Id: "s-dl", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		&v1.LiveSnapshot{
			Actions: []*v1.Event{
				{
					Seq: 5,
					Kind: &v1.Event_ApprovalRequested{
						ApprovalRequested: &v1.ApprovalRequested{
							ApprovalId: "ap-dl",
							Command:    "go test ./...",
							Deadline:   &timestamppb.Timestamp{Seconds: deadlineMs / 1000},
						},
					},
				},
			},
		},
	)
	c := makeSemanticTestCore(t, sess, nil)

	// Watch session -> schedules single-shot deadline timer with exact delay (45s), not polling.
	openBatch := c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-dl", Watched: true},
		}}},
	})
	sessTimer := findUITransientTimer(openBatch, sessionApprovalDeadlinePrefix+"s-dl")
	if sessTimer == nil || sessTimer.DelayMs != 45_000 {
		t.Fatalf("expected single-shot 45000ms session deadline timer, got %+v", sessTimer)
	}
	vmBefore, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dl"}}})
	if vmBefore.GetSession().GetDock().GetLocked() {
		t.Fatalf("expected unlocked before deadline")
	}

	// Fire deadline timer at deadlineMs -> emits SCREEN_TARGET_SESSION render and locks dock without rescheduling.
	fireBatch := c.Dispatch(&corev1.Event{
		NowMs: deadlineMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: sessTimer.TimerId,
				Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
				Key:     sessTimer.Key,
			},
		}}},
	})
	if !slices.Contains(collectRenderTargets(fireBatch), corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
		t.Fatalf("expected SCREEN_TARGET_SESSION in RenderEffect, got %v", collectRenderTargets(fireBatch))
	}
	if next := findUITransientTimer(fireBatch, sessionApprovalDeadlinePrefix+"s-dl"); next != nil {
		t.Fatalf("expected no polling reschedule after deadline, got %+v", next)
	}
	vmAfter, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dl"}}})
	if !vmAfter.GetSession().GetDock().GetLocked() {
		t.Fatalf("expected dock.locked=true after deadline timer fired")
	}

	// Home top attention card also locks at deadline.
	homeAfter, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	if !homeAfter.GetHome().GetTopAttentionCard().GetLocked() {
		t.Fatalf("expected home top attention card locked after deadline")
	}

	// Unwatching before deadline cancels the scheduled timer.
	c2 := makeSemanticTestCore(t, sess, nil)
	bWatch := c2.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-dl", Watched: true},
		}}},
	})
	if findUITransientTimer(bWatch, sessionApprovalDeadlinePrefix+"s-dl") == nil {
		t.Fatalf("expected session deadline timer on watch")
	}
	bUnwatch := c2.Dispatch(&corev1.Event{
		NowMs: nowMs + 1000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-dl", Watched: false},
		}}},
	})
	canceled := false
	for _, eff := range bUnwatch.GetEffects() {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Key == sessionApprovalDeadlinePrefix+"s-dl" {
			canceled = true
		}
	}
	if !canceled {
		t.Fatalf("expected CancelTimer for session approval deadline on unwatch")
	}

	hasCancelTimer := func(batch *corev1.EffectBatch, key string) bool {
		for _, eff := range batch.GetEffects() {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Key == key {
				return true
			}
		}
		return false
	}
	seedApprovalSession := func(c *Core, atMs int64, approval *v1.ApprovalRequested, resolvedID string) *corev1.EffectBatch {
		var actions []*v1.Event
		if approval != nil {
			actions = append(actions, &v1.Event{
				Seq:  6,
				Kind: &v1.Event_ApprovalRequested{ApprovalRequested: approval},
			})
		} else if resolvedID != "" {
			actions = append(actions, &v1.Event{
				Seq:  7,
				Kind: &v1.Event_ApprovalResolved{ApprovalResolved: &v1.ApprovalResolved{ApprovalId: resolvedID}},
			})
		}
		updated := testrelay.DemoSession("s-dl", "m-on", 0, atMs, 0,
			&v1.Session{Id: "s-dl", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
			&v1.LiveSnapshot{Actions: actions},
		)
		return c.Dispatch(&corev1.Event{
			NowMs: atMs,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
				SeedDemoWorld: &corev1.SeedDemoWorldEvent{
					Sessions:        []*corev1.DemoSession{updated},
					ReplaceSessions: true,
				},
			}}},
		})
	}

	// Deadline change reschedules both session and home timers; old timer ID is ignored.
	t.Run("deadline_change_reschedules_timer", func(t *testing.T) {
		c3 := makeSemanticTestCore(t, sess, nil)
		b1 := c3.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
				SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-dl", Watched: true},
			}}},
		})
		oldSessTimer := findUITransientTimer(b1, sessionApprovalDeadlinePrefix+"s-dl")
		if oldSessTimer == nil || oldSessTimer.DelayMs != 45_000 {
			t.Fatalf("expected initial 45000ms session deadline timer, got %+v", oldSessTimer)
		}
		atMs := nowMs + 5_000
		newDeadlineMs := nowMs + 95_000
		b2 := seedApprovalSession(c3, atMs, &v1.ApprovalRequested{
			ApprovalId: "ap-dl-2",
			Command:    "go build ./...",
			Deadline:   &timestamppb.Timestamp{Seconds: newDeadlineMs / 1000},
		}, "")
		newSessTimer := findUITransientTimer(b2, sessionApprovalDeadlinePrefix+"s-dl")
		newHomeTimer := findUITransientTimer(b2, homeApprovalDeadlineTimerKey)
		if newSessTimer == nil || newSessTimer.DelayMs != 90_000 || newSessTimer.TimerId == oldSessTimer.TimerId {
			t.Fatalf("expected rescheduled 90000ms session timer with new ID, got %+v (old %+v)", newSessTimer, oldSessTimer)
		}
		if newHomeTimer == nil || newHomeTimer.DelayMs != 90_000 {
			t.Fatalf("expected rescheduled 90000ms home timer, got %+v", newHomeTimer)
		}
		// Firing stale timer at old deadline is ignored and does not lock.
		staleBatch := c3.Dispatch(&corev1.Event{
			NowMs: deadlineMs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: oldSessTimer.TimerId,
					Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
					Key:     oldSessTimer.Key,
				},
			}}},
		})
		if slices.Contains(collectRenderTargets(staleBatch), corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
			t.Fatalf("expected stale timer to be ignored, got render targets %v", collectRenderTargets(staleBatch))
		}
		vmMid, _ := c3.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dl"}}})
		if vmMid.GetSession().GetDock().GetLocked() {
			t.Fatalf("expected dock still unlocked at old deadline after reschedule")
		}
		// Firing the rescheduled timer at newDeadlineMs locks the dock without polling.
		fireNew := c3.Dispatch(&corev1.Event{
			NowMs: newDeadlineMs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: newSessTimer.TimerId,
					Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
					Key:     newSessTimer.Key,
				},
			}}},
		})
		if !slices.Contains(collectRenderTargets(fireNew), corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
			t.Fatalf("expected SCREEN_TARGET_SESSION render on rescheduled deadline")
		}
		vmDone, _ := c3.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dl"}}})
		if !vmDone.GetSession().GetDock().GetLocked() {
			t.Fatalf("expected dock locked at new deadline")
		}
	})

	// Approval resolution cancels both session and home deadline timers.
	t.Run("approval_resolved_cancels_timers", func(t *testing.T) {
		c4 := makeSemanticTestCore(t, sess, nil)
		bWatch := c4.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
				SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-dl", Watched: true},
			}}},
		})
		if findUITransientTimer(bWatch, sessionApprovalDeadlinePrefix+"s-dl") == nil {
			t.Fatalf("expected session deadline timer on watch")
		}
		bResolved := seedApprovalSession(c4, nowMs+5_000, nil, "ap-dl")
		if !hasCancelTimer(bResolved, sessionApprovalDeadlinePrefix+"s-dl") {
			t.Fatalf("expected CancelTimer for session deadline after approval resolved")
		}
		if !hasCancelTimer(bResolved, homeApprovalDeadlineTimerKey) {
			t.Fatalf("expected CancelTimer for home deadline after approval resolved")
		}
	})

	// Home deadline timer fires independently when session is not watched.
	t.Run("home_timer_fires_independently", func(t *testing.T) {
		c5 := bootstrapReadyApp(t, []*corev1.DemoMachine{
			testrelay.DemoMachine("m-on", true, 0, &v1.MachineMeta{
				Hostname:        "DevBox",
				ProtocolVersion: sync.PeerVersion,
				Capabilities:    &v1.MachineCapabilities{ApprovalAlways: true},
				Agents:          []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}},
			}),
		}, nil)
		bSeed := seedApprovalSession(c5, nowMs+100, &v1.ApprovalRequested{
			ApprovalId: "ap-home",
			Command:    "go test ./...",
			Deadline:   &timestamppb.Timestamp{Seconds: deadlineMs / 1000},
		}, "")
		homeTimer := findUITransientTimer(bSeed, homeApprovalDeadlineTimerKey)
		if homeTimer == nil || homeTimer.DelayMs != 44_900 {
			t.Fatalf("expected 44900ms home deadline timer, got %+v", homeTimer)
		}
		if sessT := findUITransientTimer(bSeed, sessionApprovalDeadlinePrefix+"s-dl"); sessT != nil {
			t.Fatalf("expected no session deadline timer when session is unwatched, got %+v", sessT)
		}
		homeBefore, _ := c5.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
		if homeBefore.GetHome().GetTopAttentionCard().GetLocked() {
			t.Fatalf("expected home card unlocked before deadline")
		}
		fireHome := c5.Dispatch(&corev1.Event{
			NowMs: deadlineMs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: homeTimer.TimerId,
					Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
					Key:     homeTimer.Key,
				},
			}}},
		})
		targets := collectRenderTargets(fireHome)
		if !slices.Contains(targets, corev1.ScreenTarget_SCREEN_TARGET_HOME) {
			t.Fatalf("expected SCREEN_TARGET_HOME render on home deadline, got %v", targets)
		}
		if slices.Contains(targets, corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
			t.Fatalf("expected no SCREEN_TARGET_SESSION when only home timer fired, got %v", targets)
		}
		if next := findUITransientTimer(fireHome, homeApprovalDeadlineTimerKey); next != nil {
			t.Fatalf("expected no reschedule after home deadline fired, got %+v", next)
		}
		homeAfter, _ := c5.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
		card := homeAfter.GetHome().GetTopAttentionCard()
		if !card.GetLocked() || card.GetActions().GetDenySubmitEnabled() {
			t.Fatalf("expected home top attention card locked & deny_submit_enabled=false after home timer, got %+v", card)
		}
	})
}
func TestSessionModeSheetProjection(t *testing.T) {
	t.Run("terminal_override_locked_busy_and_error", func(t *testing.T) {
		// 1) Claude session in terminal-only acceptEdits with fullAccessUnavailable.
		s1 := testrelay.DemoSession("s-ae", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
			Id:                    "s-ae",
			Cwd:                   "/work/app",
			Agent:                 v1.Agent_AGENT_CLAUDE,
			PermissionMode:        "acceptEdits",
			FullAccessUnavailable: true,
		}, nil)
		c := makeSemanticTestCore(t, s1, nil)
		vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ae"}}})
		acts := vm.GetSession().GetActions()
		if acts.GetModeTerminalNotice().GetKey() != text.KeyModesCurrentTerminal {
			t.Fatalf("expected mode_terminal_notice, got %+v", acts.GetModeTerminalNotice())
		}
		if acts.GetModePermissionNotice().GetKey() != text.KeyModesPermissionNotice {
			t.Fatalf("expected mode_permission_notice for Claude, got %+v", acts.GetModePermissionNotice())
		}
		if acts.GetModeFooterText().GetKey() != text.KeySessionOnlyCurrent {
			t.Fatalf("expected session.only_current footer, got %+v", acts.GetModeFooterText())
		}
		var fullChoice *corev1.SessionModeChoiceView
		for _, ch := range acts.GetModeChoices() {
			if ch.Selected {
				t.Fatalf("no choice should be selected for acceptEdits, got %+v", ch)
			}
			if ch.Mode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS {
				fullChoice = ch
			}
		}
		if fullChoice == nil || fullChoice.Enabled || fullChoice.Danger || fullChoice.GetNote().GetKey() != text.KeyModesAgentOwn {
			t.Fatalf("unexpected unavailable full_access choice: %+v", fullChoice)
		}

		// 2) Switching mode disables all choices and switches footer to modes.switching; failing populates mode_error_text.
		b := c.Dispatch(&corev1.Event{
			NowMs: 1_791_078_061_000,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetApprovalMode{
				SessionSetApprovalMode: &corev1.SessionSetApprovalModeAction{SessionId: "s-ae", Mode: v1.ApprovalMode_APPROVAL_MODE_ASK},
			}}},
		})
		effs, _ := decodeDispatchedCommands(t, b)
		vmBusy, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ae"}}})
		if vmBusy.GetSession().GetActions().GetModeFooterText().GetKey() != text.KeyModesSwitching {
			t.Fatalf("expected modes.switching footer while busy, got %+v", vmBusy.GetSession().GetActions().GetModeFooterText())
		}
		for _, ch := range vmBusy.GetSession().GetActions().GetModeChoices() {
			if ch.Enabled {
				t.Fatalf("expected all choices disabled while busy, got %+v", ch)
			}
		}
		settleCommandFailed(c, 1_791_078_061_100, effs[0], "rejected")
		vmErr, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ae"}}})
		if vmErr.GetSession().GetActions().GetModeErrorText().GetKey() != text.KeyModesSwitchFailed {
			t.Fatalf("expected modes.switch_failed error, got %+v", vmErr.GetSession().GetActions().GetModeErrorText())
		}

		// 3) Mode-locked Full Access session disables all choices and shows modes.locked_note.
		sLocked := testrelay.DemoSession("s-lk", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
			Id:         "s-lk",
			Cwd:        "/work/app",
			Agent:      v1.Agent_AGENT_CODEX,
			Mode:       v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
			ModeLocked: true,
		}, nil)
		cLocked := makeSemanticTestCore(t, sLocked, nil)
		vmLocked, _ := cLocked.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-lk"}}})
		actsLocked := vmLocked.GetSession().GetActions()
		if actsLocked.GetModeFooterText().GetKey() != text.KeyModesLockedNote {
			t.Fatalf("expected modes.locked_note footer, got %+v", actsLocked.GetModeFooterText())
		}
		if actsLocked.GetModePermissionNotice() != nil {
			t.Fatalf("expected no permission notice for Codex, got %+v", actsLocked.GetModePermissionNotice())
		}
		for _, ch := range actsLocked.GetModeChoices() {
			if ch.Enabled || ch.Danger {
				t.Fatalf("locked mode choice must be disabled and non-danger: %+v", ch)
			}
			if ch.Mode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS && (!ch.Selected || ch.ConfirmRequired) {
				t.Fatalf("selected full_access must not require confirmation: %+v", ch)
			}
		}
	})
}

func TestSessionModelSheetProjection(t *testing.T) {
	models := []*v1.ModelInfo{
		{Slug: "m-multi", DisplayName: "Multi", Efforts: []string{"low", "high", "low"}, DefaultEffort: "high"},
		{Slug: "m-fixed", DisplayName: "Fixed", Efforts: []string{"medium", "medium"}, DefaultEffort: "medium"},
		{Slug: "m-none", DisplayName: "", Efforts: nil},
	}

	// 1) Loading state must NOT set models_error (regression: loading previously polluted models_error).
	sLoad := testrelay.DemoSession("s-ld", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
		Id: "s-ld", Cwd: "/work/app", Agent: v1.Agent_AGENT_CLAUDE, Model: "m-multi",
	}, nil)
	cLoad := makeSemanticTestCore(t, sLoad, nil)
	openBatch := cLoad.Dispatch(&corev1.Event{
		NowMs: 1_791_078_060_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{
			SessionOpen: &corev1.SessionOpenAction{SessionId: "s-ld", RefreshModels: true},
		}}},
	})
	loadEffs, loadCmds := decodeDispatchedCommands(t, openBatch)
	vmLoading, _ := cLoad.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ld"}}})
	if vmLoading.GetSession().GetActions().GetModelSheetState() != corev1.SessionModelSheetState_SESSION_MODEL_SHEET_STATE_LOADING {
		t.Fatalf("expected LOADING state, got %v", vmLoading.GetSession().GetActions().GetModelSheetState())
	}
	if vmLoading.GetSession().GetActions().GetModelsError() != nil {
		t.Fatalf("models_error must be nil while loading, got %+v", vmLoading.GetSession().GetActions().GetModelsError())
	}
	for i, cmd := range loadCmds {
		if cmd.GetListModels() != nil {
			settleCommandFailed(cLoad, 1_791_078_060_200, loadEffs[i], "offline")
		}
	}
	vmErr, _ := cLoad.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ld"}}})
	if vmErr.GetSession().GetActions().GetModelSheetState() != corev1.SessionModelSheetState_SESSION_MODEL_SHEET_STATE_ERROR {
		t.Fatalf("expected ERROR state, got %v", vmErr.GetSession().GetActions().GetModelSheetState())
	}
	if vmErr.GetSession().GetActions().GetModelsError().GetKey() != text.KeySessionModelsFailed {
		t.Fatalf("expected session.models_failed, got %+v", vmErr.GetSession().GetActions().GetModelsError())
	}

	// 2) Running turn keeps model list visible (READY) with can_switch_model=false and switch_after_turn footer.
	sRun := testrelay.DemoSession("s-run", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
		Id: "s-run", Cwd: "/work/app", Agent: v1.Agent_AGENT_CLAUDE, Model: "m-multi", Effort: "high",
	}, &v1.LiveSnapshot{Running: true})
	cRun := makeSemanticTestCore(t, sRun, models)
	vmRun, _ := cRun.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-run"}}})
	actsRun := vmRun.GetSession().GetActions()
	if actsRun.GetModelSheetState() != corev1.SessionModelSheetState_SESSION_MODEL_SHEET_STATE_READY || len(actsRun.GetModelChoices()) != 3 {
		t.Fatalf("running turn must still expose model list in READY state, got state=%v count=%d", actsRun.GetModelSheetState(), len(actsRun.GetModelChoices()))
	}
	if actsRun.CanSwitchModel || actsRun.GetModelFooterText().GetKey() != text.KeySessionSwitchAfterTurn {
		t.Fatalf("running turn must disable switching with switch_after_turn footer, got can=%v footer=%+v", actsRun.CanSwitchModel, actsRun.GetModelFooterText())
	}
	if actsRun.GetModelChoices()[2].DisplayName != "m-none" || actsRun.GetModelChoices()[2].GetNote().GetKey() != text.KeySessionNoEffort {
		t.Fatalf("expected slug fallback display_name and no_effort note, got %+v", actsRun.GetModelChoices()[2])
	}

	// 3) Single-effort model shows fixed_effort note; zero-effort model shows no_effort_adjustment note;
	// unknown/empty session model must NOT fall back to DefaultModel efforts; duplicate effort IDs are deduplicated.
	for _, tc := range []struct {
		name        string
		model       string
		wantChoices int
		wantNoteKey string
	}{
		{name: "multi_effort_dedup", model: "m-multi", wantChoices: 2, wantNoteKey: ""},
		{name: "fixed_effort_dedup", model: "m-fixed", wantChoices: 0, wantNoteKey: text.KeyModelsFixedEffort},
		{name: "no_effort", model: "m-none", wantChoices: 0, wantNoteKey: text.KeySessionNoEffortAdjustment},
		{name: "unknown_empty_model", model: "", wantChoices: 0, wantNoteKey: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testrelay.DemoSession("s-e", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
				Id: "s-e", Cwd: "/work/app", Agent: v1.Agent_AGENT_CLAUDE, Model: tc.model,
			}, nil)
			c := makeSemanticTestCore(t, s, models)
			vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-e"}}})
			acts := vm.GetSession().GetActions()
			if len(acts.GetEffortChoices()) != tc.wantChoices {
				t.Fatalf("effort_choices len = %d, want %d", len(acts.GetEffortChoices()), tc.wantChoices)
			}
			if got := acts.GetEffortNote().GetKey(); got != tc.wantNoteKey {
				t.Fatalf("effort_note key = %q, want %q", got, tc.wantNoteKey)
			}
		})
	}

	// 4) Effort-only SessionSetModelAction (empty model) resolves current session model slug, and busy/error texts populate.
	sIdle := testrelay.DemoSession("s-idle", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
		Id: "s-idle", Cwd: "/work/app", Agent: v1.Agent_AGENT_CLAUDE, Model: "m-multi", Effort: "high",
	}, nil)
	cIdle := makeSemanticTestCore(t, sIdle, models)
	bEff := cIdle.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetModel{
			SessionSetModel: &corev1.SessionSetModelAction{SessionId: "s-idle", Effort: "low"},
		}}},
	})
	effsM, cmdsM := decodeDispatchedCommands(t, bEff)
	if len(cmdsM) != 1 || cmdsM[0].GetSetModel().GetModel() != "m-multi" || cmdsM[0].GetSetModel().GetEffort() != "low" {
		t.Fatalf("expected effort-only switch to target m-multi/low, got %+v", cmdsM)
	}
	vmBusyM, _ := cIdle.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-idle"}}})
	if vmBusyM.GetSession().GetActions().CanSwitchModel || vmBusyM.GetSession().GetActions().GetModelSwitchingText().GetKey() != text.KeySessionSwitchingModel {
		t.Fatalf("expected CanSwitchModel=false and switching_model text while busy, got can=%v text=%+v",
			vmBusyM.GetSession().GetActions().CanSwitchModel, vmBusyM.GetSession().GetActions().GetModelSwitchingText())
	}
	settleCommandFailed(cIdle, 1_791_078_061_100, effsM[0], "rejected")
	vmErrM, _ := cIdle.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-idle"}}})
	if vmErrM.GetSession().GetActions().GetModelErrorText().GetKey() != text.KeySessionModelSwitchFailed {
		t.Fatalf("expected session.model_switch_failed, got %+v", vmErrM.GetSession().GetActions().GetModelErrorText())
	}
	// Raw error code without localized ErrorText/StatusText must fall back to errors.command_failed, never text.Plain(ErrorCode).
	if ui := cIdle.m.sessions.uiBySession["s-idle"]; ui != nil {
		ui.Commands["set_model:s-idle"] = &screens.SessionCommandRecord{
			Status:    corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED,
			ErrorCode: "internal_raw_code",
		}
		ui.Commands["compact:s-idle"] = &screens.SessionCommandRecord{
			Status:    corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
			Expired:   true,
			ErrorText: text.Msg(text.KeySessionForkExpired),
		}
	}
	vmRaw, _ := cIdle.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-idle"}}})
	actsRaw := vmRaw.GetSession().GetActions()
	var reasonArg *corev1.Text
	for _, a := range actsRaw.GetModelErrorText().GetArgs() {
		if a.GetName() == "reason" {
			reasonArg = a.GetTextValue()
		}
	}
	if reasonArg.GetKey() != text.KeyErrorsCommandFailed || reasonArg.GetLiteral() != "" {
		t.Fatalf("raw ErrorCode must fall back to errors.command_failed, got %+v", reasonArg)
	}
	if actsRaw.GetCompactErrorText() != nil {
		t.Fatalf("blocked compact slot must not populate compact_error_text, got %+v", actsRaw.GetCompactErrorText())
	}
	if actsRaw.GetCompactNoteText().GetKey() != text.KeySessionForkExpired {
		t.Fatalf("blocked compact slot must populate plain compact_note_text, got %+v", actsRaw.GetCompactNoteText())
	}

	// 5) Antigravity produces LOCKED state with locked model/effort labels and no footer hint.
	sAgy := testrelay.DemoSession("s-agy", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
		Id: "s-agy", Cwd: "/work/app", Agent: v1.Agent_AGENT_ANTIGRAVITY, Model: "gemini-3.1-pro", Effort: "high",
	}, nil)
	cAgy := makeSemanticTestCore(t, sAgy, []*v1.ModelInfo{
		{Slug: "gemini-3.1-pro", DisplayName: "Gemini 3.1 Pro", Efforts: []string{"low", "high"}, DefaultEffort: "high"},
	})
	vmAgy, _ := cAgy.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-agy"}}})
	actsAgy := vmAgy.GetSession().GetActions()
	if actsAgy.GetModelSheetState() != corev1.SessionModelSheetState_SESSION_MODEL_SHEET_STATE_LOCKED {
		t.Fatalf("expected LOCKED for Antigravity, got %v", actsAgy.GetModelSheetState())
	}
	if actsAgy.GetLockedModelLabel().GetLiteral() != "Gemini 3.1 Pro" || actsAgy.GetLockedEffortLabel().GetLiteral() != "high" {
		t.Fatalf("unexpected locked labels: model=%+v effort=%+v", actsAgy.GetLockedModelLabel(), actsAgy.GetLockedEffortLabel())
	}
	if actsAgy.GetModelFooterText() != nil {
		t.Fatalf("expected nil model_footer_text for LOCKED state, got %+v", actsAgy.GetModelFooterText())
	}
}

func TestSessionRenameProjection(t *testing.T) {
	sess := testrelay.DemoSession("s-ren-proj", "m-on", 0, 1_791_078_060_000, 0, &v1.Session{
		Id: "s-ren-proj", Cwd: "/work/app", Agent: v1.Agent_AGENT_CODEX,
	}, nil)
	c := makeSemanticTestCore(t, sess, nil)
	vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ren-proj"}}})
	acts := vm.GetSession().GetActions()
	if acts.GetRenameMaxCodePoints() != lists.TitleMaxCodePoints {
		t.Fatalf("RenameMaxCodePoints = %d, want %d", acts.GetRenameMaxCodePoints(), lists.TitleMaxCodePoints)
	}
	if acts.GetRenameErrorText() != nil {
		t.Fatalf("idle rename must have nil rename_error_text, got %+v", acts.GetRenameErrorText())
	}

	b := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRename{
			SessionRename: &corev1.SessionRenameAction{SessionId: "s-ren-proj", Title: "Renamed"},
		}}},
	})
	effs, _ := decodeDispatchedCommands(t, b)
	if len(effs) != 1 {
		t.Fatalf("expected 1 rename command, got %d", len(effs))
	}
	settleCommandFailed(c, 1_791_078_061_100, effs[0], "rejected")
	vmFail, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-ren-proj"}}})
	errTxt := vmFail.GetSession().GetActions().GetRenameErrorText()
	if errTxt.GetKey() != text.KeyCommonSaveFailed {
		t.Fatalf("RenameErrorText key = %q, want %q (%+v)", errTxt.GetKey(), text.KeyCommonSaveFailed, errTxt)
	}
}

func TestSessionDockUrgentAndFoldState(t *testing.T) {
	nowMs := int64(1_791_078_060_000)
	deadlineMs := nowMs + 90_000
	ap1 := &v1.ApprovalRequested{
		ApprovalId: "ap-u1",
		ToolName:   "Bash",
		Command:    "echo hi",
		Deadline:   &timestamppb.Timestamp{Seconds: deadlineMs / 1000, Nanos: int32((deadlineMs % 1000) * 1_000_000)},
	}
	sess := testrelay.DemoSession(
		"s-dock", "m-on", 1, nowMs, 0,
		&v1.Session{Id: "s-dock", Cwd: "/work/app", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		&v1.LiveSnapshot{Actions: []*v1.Event{{Seq: 1, Kind: &v1.Event_ApprovalRequested{ApprovalRequested: ap1}}}},
	)
	c := makeSemanticTestCore(t, sess, nil)

	// 1) Watch with 90s remaining: Urgent=false, Folded=false, urgent boundary timer scheduled at 30_001ms.
	bWatch := c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-dock", Watched: true},
		}}},
	})
	urgentTimer := findUITransientTimer(bWatch, "session-approval-urgent:s-dock")
	if urgentTimer == nil || urgentTimer.DelayMs != 30_001 {
		t.Fatalf("expected urgent boundary timer at 30001ms, got %+v", urgentTimer)
	}
	vm1, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dock"}}})
	dock1 := vm1.GetSession().GetDock()
	if dock1.GetUrgent() || dock1.GetFolded() {
		t.Fatalf("expected urgent=false folded=false at 90s remaining with empty draft, got urgent=%v folded=%v", dock1.GetUrgent(), dock1.GetFolded())
	}

	// Typing draft AFTER arrival does NOT retroactively fold ap-u1.
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: "s-dock"}
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 1000,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{
			DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "typing something"},
		}}},
	})
	vmDraftAfter, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dock"}}})
	if vmDraftAfter.GetSession().GetDock().GetFolded() {
		t.Fatalf("typing after dock arrival must not fold existing dock item")
	}

	// Explicit fold toggle collapses it and renders Session.
	bFold := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 1100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetDockFold{
			SessionSetDockFold: &corev1.SessionSetDockFoldAction{SessionId: "s-dock", FoldKey: dock1.GetFoldKey(), Folded: true},
		}}},
	})
	if !slices.Contains(collectRenderTargets(bFold), corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
		t.Fatalf("expected SCREEN_TARGET_SESSION render on fold toggle")
	}
	vmFolded, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dock"}}})
	if !vmFolded.GetSession().GetDock().GetFolded() {
		t.Fatalf("expected folded=true after explicit fold action")
	}

	// 2) Fire urgent timer at <60s remaining -> Urgent flips true!
	bUrgent := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 30_001,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: urgentTimer.TimerId,
				Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
				Key:     urgentTimer.Key,
			},
		}}},
	})
	if !slices.Contains(collectRenderTargets(bUrgent), corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
		t.Fatalf("expected SCREEN_TARGET_SESSION render when urgent timer fires")
	}
	vmUrgent, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dock"}}})
	if !vmUrgent.GetSession().GetDock().GetUrgent() {
		t.Fatalf("expected dock.urgent=true at <60s remaining")
	}

	// 3) New approval arrives WHILE user has draft -> starts folded=true, stays folded after clearing draft, opens on explicit toggle.
	ap2 := &v1.ApprovalRequested{
		ApprovalId: "ap-u2",
		ToolName:   "Bash",
		Command:    "rm -rf /tmp/x",
	}
	updated := testrelay.DemoSession(
		"s-dock", "m-on", 2, nowMs+31_000, 0,
		&v1.Session{Id: "s-dock", Cwd: "/work/app", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		&v1.LiveSnapshot{Actions: []*v1.Event{{Seq: 2, Kind: &v1.Event_ApprovalRequested{ApprovalRequested: ap2}}}},
	)
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 31_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Sessions:        []*corev1.DemoSession{updated},
				ReplaceSessions: true,
			},
		}}},
	})
	vmAp2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dock"}}})
	if !vmAp2.GetSession().GetDock().GetFolded() {
		t.Fatalf("new dock item arriving while drafting must start folded=true")
	}
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 32_000,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{
			DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: ""},
		}}},
	})
	vmAp2Cleared, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dock"}}})
	if !vmAp2Cleared.GetSession().GetDock().GetFolded() {
		t.Fatalf("clearing draft after arrival must keep dock folded until user expands")
	}
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 33_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetDockFold{
			SessionSetDockFold: &corev1.SessionSetDockFoldAction{SessionId: "s-dock", FoldKey: vmAp2.GetSession().GetDock().GetFoldKey(), Folded: false},
		}}},
	})
	vmAp2Open, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-dock"}}})
	if vmAp2Open.GetSession().GetDock().GetFolded() {
		t.Fatalf("expected folded=false after explicit expand action")
	}

	// 4) Resolved approval ap-u1 must be pruned from ui.DockFolded while pending ap-u2 remains.
	ui := c.m.sessions.uiBySession["s-dock"]
	if _, still := ui.DockFolded["s-dock|approval|ap-u1"]; still {
		t.Fatalf("expected resolved approval ap-u1 pruned from DockFolded, got %v", ui.DockFolded)
	}
	if _, ok := ui.DockFolded["s-dock|approval|ap-u2"]; !ok {
		t.Fatalf("expected pending approval ap-u2 kept in DockFolded, got %v", ui.DockFolded)
	}
}

func TestSessionRunningToolTickLifecycle(t *testing.T) {
	nowMs := int64(1_791_078_060_000)
	runEv := &v1.Event{
		Seq:  1,
		Time: &timestamppb.Timestamp{Seconds: nowMs / 1000},
		Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{CallId: "c1", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "make test"}},
	}
	sess := testrelay.DemoSession(
		"s-tool", "m-on", 1, nowMs, 0,
		&v1.Session{Id: "s-tool", Cwd: "/work/app", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		nil,
	)
	c := makeSemanticTestCore(t, sess, nil)
	rawEv, err := proto.Marshal(runEv)
	if err != nil {
		t.Fatalf("marshal runEv: %v", err)
	}
	c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				SessionEvents: []*corev1.DemoSessionEvents{{SessionId: "s-tool", RawEvents: [][]byte{rawEv}, Replace: true}},
			},
		}}},
	})
	hasCancel := func(b *corev1.EffectBatch, key string) bool {
		for _, eff := range b.GetEffects() {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Key == key {
				return true
			}
		}
		return false
	}

	// Not visible yet -> no tool tick timer scheduled.
	bWatch := c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-tool", Watched: true},
		}}},
	})
	if findUITransientTimer(bWatch, "session-tool:s-tool") != nil {
		t.Fatalf("must not schedule tool tick timer when session is not visible")
	}

	// Enter visible session -> schedules 1000ms tick timer.
	bVis := c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "s-tool", OwnerId: "o1"},
		}}},
	})
	tmr := findUITransientTimer(bVis, "session-tool:s-tool")
	if tmr == nil || tmr.DelayMs != 1_000 {
		t.Fatalf("expected 1000ms session-tool timer when visible and running, got %+v", tmr)
	}

	// Fire tick at +1s -> renders Session with 0:01 and reschedules next 1s tick.
	bTick := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 1_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: tmr.TimerId, Kind: tmr.Kind, Key: tmr.Key},
		}}},
	})
	if !slices.Contains(collectRenderTargets(bTick), corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
		t.Fatalf("expected SCREEN_TARGET_SESSION render on tool tick")
	}
	if next := findUITransientTimer(bTick, "session-tool:s-tool"); next == nil || next.DelayMs != 1_000 {
		t.Fatalf("expected rescheduled 1000ms session-tool timer, got %+v", next)
	}
	vmTick, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-tool"}}})
	var gotDur string
	for _, it := range vmTick.GetSession().GetTimeline().GetItems() {
		if tc := it.GetToolCall(); tc != nil && len(tc.GetRunningMetaText().GetArgs()) > 0 {
			gotDur = tc.GetRunningMetaText().GetArgs()[0].GetStrValue()
		}
	}
	if gotDur != "0:01" {
		t.Fatalf("expected elapsed 0:01 after +1s tick, got %q", gotDur)
	}

	// Background -> cancels timer; foreground -> reschedules.
	bBg := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 1_500,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
		}}},
	})
	if !hasCancel(bBg, "session-tool:s-tool") {
		t.Fatalf("expected session-tool timer canceled on background")
	}
	bFg := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 2_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
		}}},
	})
	if findUITransientTimer(bFg, "session-tool:s-tool") == nil {
		t.Fatalf("expected session-tool timer rescheduled on foreground")
	}

	// Leave visible session -> cancels timer.
	bLeave := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 2_500,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "", OwnerId: "o1"},
		}}},
	})
	if !hasCancel(bLeave, "session-tool:s-tool") {
		t.Fatalf("expected session-tool timer canceled on leaving session")
	}

	// Unknown machine (lm == nil) treats running tool as frozen and must NOT schedule 1s tick.
	unknownSess := testrelay.DemoSession(
		"s-unk-mac", "m-missing", 1, nowMs+3_000, 0,
		&v1.Session{Id: "s-unk-mac", Cwd: "/work/app", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		nil,
	)
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 3_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Sessions:      []*corev1.DemoSession{unknownSess},
				SessionEvents: []*corev1.DemoSessionEvents{{SessionId: "s-unk-mac", RawEvents: [][]byte{rawEv}, Replace: true}},
			},
		}}},
	})
	bUnkVis := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 3_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "s-unk-mac", OwnerId: "o1"},
		}}},
	})
	if tmr := findUITransientTimer(bUnkVis, "session-tool:s-unk-mac"); tmr != nil {
		t.Fatalf("must not schedule tool tick timer when machine is unknown (lm == nil), got %+v", tmr)
	}
}

func TestSessionAbsentAndOpeningTimers(t *testing.T) {
	nowMs := int64(1_791_078_060_000)
	c := New()
	t.Cleanup(c.Close)
	c.m.sync.SecurityEngine().SetAuthToken("tok-open", nowMs+7*86_400_000)
	effStart := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 10,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	legID := testrelay.FindOpenStreamLeg(effStart.Effects)
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 20,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs + 20},
		}}},
	})
	hasCancel := func(b *corev1.EffectBatch, key string) bool {
		for _, eff := range b.GetEffects() {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Key == key {
				return true
			}
		}
		return false
	}

	// Open unknown session s-wait -> lookup in flight (AbsentKind=LOADING), schedules 300ms anti-flash timer; initial stage is HIDDEN.
	bOpen := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{
			SessionOpen: &corev1.SessionOpenAction{SessionId: "s-wait"},
		}}},
	})
	t300 := findUITransientTimer(bOpen, "session-open:s-wait")
	if t300 == nil || t300.DelayMs != 300 {
		t.Fatalf("expected 300ms anti-flash opening timer, got %+v", t300)
	}
	vm0, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-wait"}}})
	if vm0.GetSession().GetHeader().GetAbsentStage() != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_HIDDEN ||
		vm0.GetSession().GetTimeline().GetOpeningStage() != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_HIDDEN {
		t.Fatalf("0..300ms must be HIDDEN, got absent=%v stage=%v", vm0.GetSession().GetHeader().GetAbsentStage(), vm0.GetSession().GetTimeline().GetOpeningStage())
	}

	// Fire 300ms timer -> PLACEHOLDER + schedules 4700ms slow timer.
	b300 := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 400,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: t300.TimerId, Kind: t300.Kind, Key: t300.Key},
		}}},
	})
	if !slices.Contains(collectRenderTargets(b300), corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
		t.Fatalf("expected SCREEN_TARGET_SESSION render at 300ms")
	}
	tSlow := findUITransientTimer(b300, "session-open:s-wait")
	if tSlow == nil || tSlow.DelayMs != 4_700 {
		t.Fatalf("expected 4700ms slow opening timer, got %+v", tSlow)
	}
	vm300, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-wait"}}})
	if vm300.GetSession().GetHeader().GetAbsentStage() != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_PLACEHOLDER ||
		vm300.GetSession().GetTimeline().GetOpeningStage() != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_PLACEHOLDER ||
		vm300.GetSession().GetHeader().GetAbsentCanRetry() {
		t.Fatalf("300ms..5000ms must be PLACEHOLDER without retry, got absent=%v stage=%v canRetry=%v",
			vm300.GetSession().GetHeader().GetAbsentStage(), vm300.GetSession().GetTimeline().GetOpeningStage(), vm300.GetSession().GetHeader().GetAbsentCanRetry())
	}

	// Fire 5000ms timer while connected -> SLOW + opening_slow text + canRetry=true.
	bSlow := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 5_100,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: tSlow.TimerId, Kind: tSlow.Kind, Key: tSlow.Key},
		}}},
	})
	if !slices.Contains(collectRenderTargets(bSlow), corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
		t.Fatalf("expected SCREEN_TARGET_SESSION render at 5000ms")
	}
	vmSlow, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-wait"}}})
	if vmSlow.GetSession().GetHeader().GetAbsentStage() != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_SLOW ||
		vmSlow.GetSession().GetTimeline().GetOpeningStage() != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_SLOW ||
		vmSlow.GetSession().GetTimeline().GetOpeningSlowText().GetKey() != text.KeySessionOpeningSlow ||
		!vmSlow.GetSession().GetHeader().GetAbsentCanRetry() {
		t.Fatalf("5000ms connected must be SLOW with opening_slow & canRetry=true, got absent=%v stage=%v slow=%+v canRetry=%v",
			vmSlow.GetSession().GetHeader().GetAbsentStage(), vmSlow.GetSession().GetTimeline().GetOpeningStage(), vmSlow.GetSession().GetTimeline().GetOpeningSlowText(), vmSlow.GetSession().GetHeader().GetAbsentCanRetry())
	}

	// Offline degrades SLOW back to PLACEHOLDER (leaves offline status to connection bar).
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 5_200,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: false},
		}}},
	})
	vmOff, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-wait"}}})
	if vmOff.GetSession().GetTimeline().GetOpeningStage() != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_PLACEHOLDER ||
		vmOff.GetSession().GetHeader().GetAbsentCanRetry() {
		t.Fatalf("offline must degrade SLOW to PLACEHOLDER with canRetry=false, got stage=%v canRetry=%v",
			vmOff.GetSession().GetTimeline().GetOpeningStage(), vmOff.GetSession().GetHeader().GetAbsentCanRetry())
	}

	// Retry resets opening stage back to HIDDEN and reschedules 300ms timer.
	bRetry := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 5_300,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRetryLoad{
			SessionRetryLoad: &corev1.SessionRetryLoadAction{SessionId: "s-wait"},
		}}},
	})
	if tRetry := findUITransientTimer(bRetry, "session-open:s-wait"); tRetry == nil || tRetry.DelayMs != 300 {
		t.Fatalf("expected retry to reschedule 300ms timer, got %+v", tRetry)
	}

	// Unwatching cancels the opening timer.
	bUnwatch := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 5_400,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-wait", Watched: false},
		}}},
	})
	if !hasCancel(bUnwatch, "session-open:s-wait") {
		t.Fatalf("expected session-open timer canceled on unwatch")
	}
}

func TestReconcileSessionTimersGatingAndNoLRU(t *testing.T) {
	nowMs := int64(1_791_078_060_000)
	sess := testrelay.DemoSession(
		"s-gate", "m-on", 1, nowMs, 0,
		&v1.Session{Id: "s-gate", Cwd: "/work/app", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_IDLE},
		nil,
	)
	c := makeSemanticTestCore(t, sess, nil)
	c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{
			SessionOpen: &corev1.SessionOpenAction{SessionId: "s-gate"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "s-gate", OwnerId: "o1"},
		}}},
	})
	// Prime UI entry so we can detect LRU bumps.
	c.m.sessions.ensureUI("s-gate")

	callsBefore := c.m.sync.SessionSnapshotCalls()
	lruBefore := c.m.sessions.uiLastUsedSeq["s-gate"]

	// High-frequency unrelated events (terminal stream frames, clock ticks, unrelated timers)
	// must NOT trigger SessionSnapshot or bump LRU.
	for i := int64(1); i <= 5; i++ {
		beforeTerm := c.m.sync.SessionSnapshotCalls()
		c.Dispatch(&corev1.Event{
			NowMs: nowMs + i*100,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalStream{
				TerminalStream: &corev1.TerminalStreamEvent{TerminalId: "term-1", Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true},
			}}},
		})
		if got := c.m.sync.SessionSnapshotCalls(); got != beforeTerm {
			t.Fatalf("iter %d TerminalStream triggered %d SessionSnapshot calls (want 0)", i, got-beforeTerm)
		}
		beforeClk := c.m.sync.SessionSnapshotCalls()
		c.Dispatch(&corev1.Event{
			NowMs: nowMs + i*100 + 50,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
				ClockUpdated: &corev1.LocalCalendar{NowMs: nowMs + i*100 + 50},
			}}},
		})
		if got := c.m.sync.SessionSnapshotCalls(); got != beforeClk {
			t.Fatalf("iter %d ClockUpdated triggered %d SessionSnapshot calls (want 0)", i, got-beforeClk)
		}
	}

	if got := c.m.sync.SessionSnapshotCalls(); got != callsBefore {
		t.Fatalf("unrelated high-frequency events triggered %d SessionSnapshot calls (want 0)", got-callsBefore)
	}
	if got := c.m.sessions.uiLastUsedSeq["s-gate"]; got != lruBefore {
		t.Fatalf("reconcile timers bumped LRU seq from %d to %d", lruBefore, got)
	}
}

func TestSessionComposerGatingAndInterruptError(t *testing.T) {
	runSess := testrelay.DemoSession("s-int", "m-on", 0, 1_791_078_060_000, 0,
		&v1.Session{
			Id:     "s-int",
			Cwd:    "/Users/me/proj",
			Agent:  v1.Agent_AGENT_CLAUDE,
			Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
		},
		&v1.LiveSnapshot{Running: true},
	)
	c := makeSemanticTestCore(t, runSess, nil)
	viewSess := func(sid string) *corev1.SessionViewModel {
		t.Helper()
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
		if err != nil {
			t.Fatal(err)
		}
		return vm.GetSession()
	}

	// Missing session still sets non-UNSPECIFIED default send mode and shows disabled reason.
	missingComp := viewSess("s-missing").GetComposer()
	if missingComp.GetDefaultSendMode() == v1.SendMode_SEND_MODE_UNSPECIFIED {
		t.Fatalf("expected non-UNSPECIFIED default_send_mode for missing session")
	}
	if !missingComp.GetShowDisabledReason() {
		t.Fatalf("expected show_disabled_reason=true for missing session")
	}

	// Running session: interrupt is visible and enabled with no error.
	svm := viewSess("s-int")
	if !svm.GetActions().GetCanInterrupt() || !svm.GetComposer().GetCanInterrupt() || !svm.GetComposer().GetInterruptVisible() {
		t.Fatalf("expected CanInterrupt=true and InterruptVisible=true, got actions=%v comp=%v vis=%v",
			svm.GetActions().GetCanInterrupt(), svm.GetComposer().GetCanInterrupt(), svm.GetComposer().GetInterruptVisible())
	}
	if svm.GetComposer().GetInterruptError() != nil {
		t.Fatalf("expected nil interrupt_error initially, got %+v", svm.GetComposer().GetInterruptError())
	}

	// Dispatch INTERRUPT -> while busy, CanInterrupt must become false and InterruptError stays nil.
	b1 := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
			SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
				SessionId: "s-int",
				Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_INTERRUPT,
			},
		}}},
	})
	cmds1, _ := decodeDispatchedCommands(t, b1)
	if len(cmds1) != 1 {
		t.Fatalf("expected 1 interrupt command, got %d", len(cmds1))
	}
	svm = viewSess("s-int")
	if svm.GetActions().GetCanInterrupt() || svm.GetComposer().GetCanInterrupt() {
		t.Fatalf("expected CanInterrupt=false while interrupt is busy, got actions=%v comp=%v",
			svm.GetActions().GetCanInterrupt(), svm.GetComposer().GetCanInterrupt())
	}
	if svm.GetComposer().GetInterruptError() != nil {
		t.Fatalf("expected nil interrupt_error while busy, got %+v", svm.GetComposer().GetInterruptError())
	}
	if svm.GetComposer().GetTrayVisible() {
		t.Fatalf("expected tray_visible=false when pending tray is empty")
	}
	var intMenu *corev1.SessionMenuItemView
	for _, mi := range svm.GetActions().GetMenuItems() {
		if mi.GetKind() == corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_INTERRUPT {
			intMenu = mi
			break
		}
	}
	if intMenu == nil || intMenu.GetEnabled() || !intMenu.GetBusy() || !intMenu.GetDanger() || intMenu.GetNoteText() != nil {
		t.Fatalf("expected busy interrupt menu item (enabled=false busy=true danger=true note=nil), got %+v", intMenu)
	}

	// Settle INTERRUPT failed -> CanInterrupt becomes true again and InterruptError carries session.interrupt_failed.
	settleCommandFailed(c, 1_791_078_061_100, cmds1[0], "failed_precondition")
	svm = viewSess("s-int")
	if !svm.GetActions().GetCanInterrupt() || !svm.GetComposer().GetCanInterrupt() {
		t.Fatalf("expected CanInterrupt=true after failure settle")
	}
	if errTxt := svm.GetComposer().GetInterruptError(); errTxt == nil || errTxt.GetKey() != text.KeySessionInterruptFailed {
		t.Fatalf("expected composer.interrupt_error key %q, got %+v", text.KeySessionInterruptFailed, errTxt)
	}

	// Retry INTERRUPT -> while retrying, stale InterruptError must clear and CanInterrupt becomes false again.
	b2 := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSimpleCommand{
			SessionSimpleCommand: &corev1.SessionSimpleCommandAction{
				SessionId: "s-int",
				Kind:      corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_INTERRUPT,
			},
		}}},
	})
	cmds2, _ := decodeDispatchedCommands(t, b2)
	if len(cmds2) != 1 {
		t.Fatalf("expected 1 retry interrupt command, got %d", len(cmds2))
	}
	svm = viewSess("s-int")
	if svm.GetComposer().GetInterruptError() != nil {
		t.Fatalf("expected stale interrupt_error hidden while retrying, got %+v", svm.GetComposer().GetInterruptError())
	}
	if svm.GetComposer().GetCanInterrupt() {
		t.Fatalf("expected CanInterrupt=false while retrying")
	}
}
