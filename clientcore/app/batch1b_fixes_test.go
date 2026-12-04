package app

import (
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestDispatchPreservesSyncEffectsAndDirtyWhenEventNotConsumed(t *testing.T) {
	c := New()
	fx := testrelay.New(t, 1_000)
	fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect {
		return c.Dispatch(ev).GetEffects()
	}, 1_000)
	c.m.sync.SecurityEngine().SetAuthToken("tok-1", 1_000+7*86_400_000)

	// Start sync so cold-start grace timer is armed until MonoMs = 2_500.
	startBatch := c.Dispatch(&corev1.Event{
		NowMs:      1_000,
		MonoMs:     1_000,
		RandomIds:  []string{"r1", "r2", "r3", "r4", "r5", "r6"},
		UnitFloats: []float64{0.1, 0.2, 0.3, 0.4, 0.5, 0.6},
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var coldStartTimerID uint64
	for _, eff := range startBatch.Effects {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil &&
			st.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE &&
			st.Key == "cold-start" {
			coldStartTimerID = st.TimerId
		}
	}
	if coldStartTimerID == 0 {
		t.Fatal("expected cold-start grace timer on START")
	}

	// Dispatch a UI-only event (not consumed by sync.HandleEvent) whose MonoMs
	// crosses coldStartGraceUntilMs. Even though dispatchUI is a no-op (same locale),
	// Dispatch must preserve syncRes's CancelTimer and Dirty flags (Home/Connection/etc.).
	uiBatch := c.Dispatch(&corev1.Event{
		NowMs:  3_000,
		MonoMs: 3_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_LocaleChanged{
			LocaleChanged: &corev1.LocaleChangedEvent{UiLocale: c.m.state.UILocale},
		}}},
	})

	sawCancel := false
	sawConnRender := false
	sawHomeRender := false
	for _, eff := range uiBatch.Effects {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil &&
			ct.TimerId == coldStartTimerID &&
			ct.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE &&
			ct.Key == "cold-start" {
			sawCancel = true
		}
		if r := eff.GetLifecycle().GetRender(); r != nil {
			if slices.Contains(r.Screens, corev1.ScreenTarget_SCREEN_TARGET_CONNECTION) {
				sawConnRender = true
			}
			if slices.Contains(r.Screens, corev1.ScreenTarget_SCREEN_TARGET_HOME) {
				sawHomeRender = true
			}
		}
	}
	if !sawCancel {
		t.Fatalf("expected non-consumed UI dispatch to preserve sync CancelTimer for expired cold-start grace, got %+v", uiBatch.Effects)
	}
	if !sawHomeRender || !sawConnRender {
		t.Fatalf("expected non-consumed UI dispatch to preserve sync Dirty flags (home=%v conn=%v), got %+v", sawHomeRender, sawConnRender, uiBatch.Effects)
	}
}

func TestProcessSecurityEffectsDecoratesExtraAndMergesDirty(t *testing.T) {
	c := New()
	sc := c.m.ensureSec()

	// Seed an in-process workflow result (WorkflowDismissUpgradeNotice completes synchronously
	// in-process with EmitEffect=false and queues a WorkflowResult).
	var actionID uint64
	prev, sctx := c.m.sync.BeginStep()
	c.runSecOp(sctx, security.WorkflowRequest{Kind: security.WorkflowDismissUpgradeNotice}, func(ctx *sync.StepContext, _ *security.WorkflowResult, _ *corev1.Text) []*corev1.Effect {
		ctx.Dirty.MarkConnection()
		ctx.Dirty.MarkDirect()
		sc.refreshDevicesRequested = true
		return []*corev1.Effect{
			{Domain: &corev1.Effect_Transport{Transport: &corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalStateChanged{
				TerminalStateChanged: &corev1.TerminalStateChangedEffect{
					StreamId: "term-1",
					State:    corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED,
					Reason:   corev1.TerminalStateReason_TERMINAL_STATE_REASON_CONFLICT,
				},
			}}}},
			{Domain: &corev1.Effect_Media{Media: &corev1.MediaEffect{Effect: &corev1.MediaEffect_SessionImageLoaded{
				SessionImageLoaded: &corev1.SessionImageLoadedEffect{
					SessionId: "s1",
					ImageId:   "img1",
					Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_BAD,
					ErrorCode: "format_mismatch",
				},
			}}}},
		}
	})
	for id := range sc.pendingActions {
		actionID = id
	}
	_ = c.m.sync.EndStep(prev, sctx)
	if actionID == 0 {
		t.Fatal("expected pending action registered")
	}

	var secRes sync.StepResult
	out := c.processSecurityEffects(nil, nil, security.BootstrapErrorMeta{}, 10_000, &secRes)

	if !secRes.Dirty.Connection || !secRes.Dirty.Direct {
		t.Fatalf("expected processSecurityEffects to merge nested step Dirty flags, got %+v", secRes.Dirty)
	}
	if sc.refreshDevicesRequested {
		t.Fatal("expected refreshDevicesRequested triggered inside onDone to be processed and cleared")
	}
	if c.m.sync.SecurityEngine().HasWorkflowResults() {
		t.Fatal("expected no dangling workflow results after processSecurityEffects")
	}

	var sawTerm, sawImg bool
	for _, eff := range out {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.StreamId == "term-1" {
			sawTerm = true
			if st.ReasonText == nil || st.ReasonText.Key == "" {
				t.Fatalf("expected onDone extra TerminalStateChanged effect to be decorated, got %+v", st)
			}
		}
		if img := eff.GetMedia().GetSessionImageLoaded(); img != nil && img.ImageId == "img1" {
			sawImg = true
			if img.ErrorText == nil || img.ErrorText.Key == "" {
				t.Fatalf("expected onDone extra SessionImageLoaded effect to be decorated, got %+v", img)
			}
		}
	}
	if !sawTerm || !sawImg {
		t.Fatalf("expected both extra effects in output (sawTerm=%v sawImg=%v)", sawTerm, sawImg)
	}
}

func makeMultiStepQuestionSession(sid, qID string, numSteps int) *corev1.DemoSession {
	qs := make([]*v1.Question, numSteps)
	for i := range numSteps {
		qs[i] = &v1.Question{
			Header: "Step",
			Text:   "Pick one",
			Options: []*v1.QuestionOption{
				{Label: "Alpha"},
				{Label: "Beta"},
			},
		}
	}
	return testrelay.DemoSession(sid, "m-on", 1, 1, 1, &v1.Session{
		Id:     sid,
		Cwd:    "/repo/demo",
		Agent:  v1.Agent_AGENT_CLAUDE,
		Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
	}, &v1.LiveSnapshot{
		Session: &v1.Session{Id: sid, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		Actions: []*v1.Event{{
			Seq: 5,
			Kind: &v1.Event_QuestionAsked{
				QuestionAsked: &v1.QuestionAsked{
					QuestionId: qID,
					Questions:  qs,
				},
			},
		}},
	})
}

func TestMultiStepQuestionSettlementAndLocalSucceededItems(t *testing.T) {
	const sid = "s-multi-q"
	const qID = "q-multi-1"
	c := makeSemanticTestCore(t, makeMultiStepQuestionSession(sid, qID, 2), nil)

	// Submit step 0.
	b0 := c.Dispatch(&corev1.Event{
		NowMs: 2_000,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{
			SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{
				SessionId:  sid,
				QuestionId: qID,
				OptionNum:  1,
			},
		}}},
	})
	dcs0, _ := decodeDispatchedCommands(t, b0)
	if len(dcs0) != 1 {
		t.Fatalf("expected 1 dispatched command for step 0, got %d", len(dcs0))
	}

	// Simulate projection briefly missing the question's step count (Questions: nil)
	// while the question is still pending right when step 0 settles.
	c.Dispatch(&corev1.Event{
		NowMs: 2_050,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Sessions: []*corev1.DemoSession{
					testrelay.DemoSession(sid, "m-on", 2, 2, 2, &v1.Session{
						Id:     sid,
						Cwd:    "/repo/demo",
						Agent:  v1.Agent_AGENT_CLAUDE,
						Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
					}, &v1.LiveSnapshot{
						Session: &v1.Session{Id: sid, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
						Actions: []*v1.Event{{
							Seq: 5,
							Kind: &v1.Event_QuestionAsked{
								QuestionAsked: &v1.QuestionAsked{
									QuestionId: qID,
								},
							},
						}},
					}),
				},
			},
		}}},
	})

	// Settle step 0: must use recorded questionTotal=2, advance to index 1,
	// and MUST NOT set QuestionCompleted or LocalSucceededItems yet.
	settleCommandOK(c, 2_100, dcs0[0], nil)
	ui := c.m.ensureSessionStore().ensureUI(sid)
	if ui.QuestionIndexByID[qID] != 1 {
		t.Fatalf("expected QuestionIndexByID[%q]=1 after step 0, got %d", qID, ui.QuestionIndexByID[qID])
	}
	if ui.QuestionCompleted[qID] {
		t.Fatalf("step 0 of 2-step question must not set QuestionCompleted")
	}
	if ui.LocalSucceededItems["question:"+qID] {
		t.Fatalf("step 0 of 2-step question must not set LocalSucceededItems")
	}

	// Restore projection with the 2-step question and answer final step (index 1).
	c.Dispatch(&corev1.Event{
		NowMs: 2_150,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Sessions: []*corev1.DemoSession{makeMultiStepQuestionSession(sid, qID, 2)},
			},
		}}},
	})
	b1 := c.Dispatch(&corev1.Event{
		NowMs: 2_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{
			SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{
				SessionId:  sid,
				QuestionId: qID,
				OptionNum:  2,
			},
		}}},
	})
	dcs1, _ := decodeDispatchedCommands(t, b1)
	if len(dcs1) != 1 {
		t.Fatalf("expected 1 dispatched command for step 1, got %d", len(dcs1))
	}
	settleCommandOK(c, 2_300, dcs1[0], nil)
	if !ui.QuestionCompleted[qID] {
		t.Fatalf("final step must set QuestionCompleted[%q]=true", qID)
	}
	if !ui.LocalSucceededItems["question:"+qID] {
		t.Fatalf("final step must set LocalSucceededItems[question:%s]=true", qID)
	}
}

func TestSessionSetQuestionIndexValidation(t *testing.T) {
	const sid = "s-qidx"
	const qID = "q-idx-1"
	c := makeSemanticTestCore(t, makeMultiStepQuestionSession(sid, qID, 3), nil)
	ui := c.m.ensureSessionStore().ensureUI(sid)

	setIdx := func(q string, idx int32) {
		c.Dispatch(&corev1.Event{
			NowMs: 2_000,
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionSetQuestionIndex{
				SessionSetQuestionIndex: &corev1.SessionQuestionStepAction{
					SessionId:     sid,
					QuestionId:    q,
					QuestionIndex: idx,
				},
			}}},
		})
	}

	// Out-of-bounds and unknown question must be rejected.
	setIdx(qID, -1)
	setIdx(qID, 3)
	setIdx("unknown-q", 0)
	if ui.QuestionIndexByID[qID] != 0 {
		t.Fatalf("expected invalid indices rejected, got %d", ui.QuestionIndexByID[qID])
	}
	if _, ok := ui.QuestionIndexByID["unknown-q"]; ok {
		t.Fatalf("expected unknown question index ignored")
	}

	// Valid index within [0, 2] succeeds.
	setIdx(qID, 2)
	if ui.QuestionIndexByID[qID] != 2 {
		t.Fatalf("expected valid index 2 accepted, got %d", ui.QuestionIndexByID[qID])
	}

	// While a step submission is in flight, changing index must be ignored.
	b := c.Dispatch(&corev1.Event{
		NowMs: 2_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAnswerQuestion{
			SessionAnswerQuestion: &corev1.SessionAnswerQuestionAction{
				SessionId:  sid,
				QuestionId: qID,
				OptionNum:  1,
			},
		}}},
	})
	dcs, _ := decodeDispatchedCommands(t, b)
	if len(dcs) != 1 {
		t.Fatalf("expected 1 dispatched command, got %d", len(dcs))
	}
	setIdx(qID, 1)
	if ui.QuestionIndexByID[qID] != 2 {
		t.Fatalf("expected index change blocked while in-flight, got %d", ui.QuestionIndexByID[qID])
	}

	// Settle final step -> QuestionCompleted=true -> changing index must remain blocked.
	settleCommandOK(c, 2_200, dcs[0], nil)
	if !ui.QuestionCompleted[qID] {
		t.Fatal("expected question completed")
	}
	setIdx(qID, 0)
	if ui.QuestionIndexByID[qID] != 2 {
		t.Fatalf("expected index change blocked after QuestionCompleted, got %d", ui.QuestionIndexByID[qID])
	}
}
