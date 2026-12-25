package app

import (
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/sharedfiles"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

func TestSyncStopCancelsPushAndDirectAppTimersWithoutOrphaningOtherAppTimers(t *testing.T) {
	c := New()
	defer c.Close()

	fx := testrelay.New(t, 1_000)
	fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect {
		return c.Dispatch(ev).GetEffects()
	}, 1_000)
	c.m.sync.SecurityEngine().SetAuthToken("tok-1", 1_000+7*86_400_000)

	c.Dispatch(&corev1.Event{
		NowMs:      1_000,
		MonoMs:     1_000,
		RandomIds:  []string{"r1", "r2", "r3", "r4", "r5", "r6"},
		UnitFloats: []float64{0.1, 0.2, 0.3, 0.4, 0.5, 0.6},
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})

	// Schedule push retry, direct sheet timers, debounced draft write, and an unrelated app timer (SESSION_STEER_GRACE).
	extra := c.m.ensureSettings()
	me := extra.EnsureMachine("m-1")
	var setupEffs []*corev1.Effect
	c.runSyncStep(&setupEffs, nil, func(ctx *sync.StepContext) {
		extra.PushRetryScheduled = true
		extra.PushRetryBackoffMs = 5_000
		c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_PUSH_RETRY, pushRetryTimerKey, 5_000)
		c.setDirectTimer(ctx, &me.DirectTrying, true, directTryingPrefix, "m-1", 3_000)
		c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE, "s-1", 5_000)
	})
	mgr := c.m.ensureAttachments()
	mgr.persistDrafts = true
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: "s-1"}
	d := c.ensureDraftState(scope)
	d.loadState = draftLoadLoaded
	d.text = "unsaved draft"
	d.writeDebouncePending = true
	c.runSyncStep(&setupEffs, nil, func(ctx *sync.StepContext) {
		c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, draftWriteDebounceTimerPrefix+d.key, 500)
	})

	stopBatch := c.Dispatch(&corev1.Event{
		NowMs:  2_000,
		MonoMs: 2_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})

	var sawPushCancel, sawDirectCancel, sawGraceCancel, sawDraftWrite bool
	for _, eff := range stopBatch.GetEffects() {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil {
			switch {
			case ct.Kind == corev1.TimerKind_TIMER_KIND_PUSH_RETRY && ct.Key == pushRetryTimerKey:
				sawPushCancel = true
			case ct.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && ct.Key == directTryingPrefix+"m-1":
				sawDirectCancel = true
			case ct.Kind == corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE && ct.Key == "s-1":
				sawGraceCancel = true
			}
		}
		if eff.GetMedia().GetDraftStorageWrite() != nil {
			sawDraftWrite = true
		}
	}
	if !sawPushCancel || extra.PushRetryScheduled {
		t.Fatalf("expected STOP to explicitly cancel push retry timer and clear flag (cancel=%v flag=%v)", sawPushCancel, extra.PushRetryScheduled)
	}
	if !sawDirectCancel || me.DirectTrying {
		t.Fatalf("expected STOP to explicitly cancel direct sheet timer and clear flag (cancel=%v flag=%v)", sawDirectCancel, me.DirectTrying)
	}
	if !sawDraftWrite || d.writeDebouncePending {
		t.Fatalf("expected STOP to flush debounced draft write (write=%v pending=%v)", sawDraftWrite, d.writeDebouncePending)
	}
	if sawGraceCancel || !c.m.sync.IsAppTimerActive(corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE, "s-1") {
		t.Fatalf("normal STOP must preserve app-owned SESSION_STEER_GRACE timer (cancel=%v active=%v)", sawGraceCancel, c.m.sync.IsAppTimerActive(corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE, "s-1"))
	}

	// Logout (StopAllForLogout) must cancel ALL timers including app-owned SESSION_STEER_GRACE.
	logoutBatch := c.Dispatch(&corev1.Event{
		NowMs:  3_000,
		MonoMs: 3_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{
			ExternalLogout: &corev1.ExternalLogoutEvent{},
		}}},
	})
	sawLogoutGraceCancel := false
	for _, eff := range logoutBatch.GetEffects() {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil &&
			ct.Kind == corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE && ct.Key == "s-1" {
			sawLogoutGraceCancel = true
		}
	}
	if !sawLogoutGraceCancel {
		t.Fatalf("expected StopAllForLogout to cancel app-owned SESSION_STEER_GRACE timer")
	}
}

func TestRunSyncStepDrainsNestedSettledCommands(t *testing.T) {
	// Part A: settleAttachmentUpload stale-outcome branch pumps queued file upload whose
	// SubmitCommand fails synchronously (machine offline/untrusted); nested Settled must
	// drain via runSyncStep so the queued item settles instead of deadlocking the upload slot.
	h := newAttHarness(t, false, false)
	c := h.core
	mgr := c.m.ensureAttachments()

	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: h.sessionID}
	d := c.ensureDraftState(scope)
	d.loadState = draftLoadLoaded
	d.activated = true

	// Seed a queued file item ready for BeginUpload on an unreachable/unknown machine so SubmitCommand settles synchronously.
	queued := &attItem{
		id:              "f-queued",
		kind:            corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_FILE,
		fileName:        "report.pdf",
		displayName:     "report.pdf",
		sourceRef:       "local://report.pdf",
		sizeBytes:       1024,
		sha256:          attTestHash(0x42),
		targetMachineID: "m-missing",
		state:           corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_UPLOADING,
		phase:           attPhaseQueuedUpload,
		generation:      1,
	}
	d.items = append(d.items, queued)
	mgr.fileUploadQueue = append(mgr.fileUploadQueue, attPrepareRef{
		ownerKind:  attOwnerDraft,
		ownerKey:   d.key,
		itemID:     queued.id,
		generation: queued.generation,
	})
	// Register a stale in-flight upload request that belongs to a deleted item.
	staleActiveReq := ""
	mgr.inFlightReqs.track(&staleActiveReq, "req-stale", attActiveUploadMeta{
		ownerKind:  attOwnerDraft,
		ownerKey:   d.key,
		itemID:     "deleted-item",
		generation: 1,
		step:       attPhaseBegin,
		machineID:  h.machineA,
	})

	// Mark target machine unreachable so SubmitCommand fails synchronously inside pumpAttachmentQueues.
	if mac := c.m.findMachine(h.machineA); mac != nil {
		mac.Online = false
	}

	var effs []*corev1.Effect
	var dirty sync.DirtyFlags
	c.drainSettledCommands([]sync.SettledCommand{{
		RequestID: "req-stale",
		Category:  outcome.NotSent,
		ErrorCode: "disconnected",
	}}, &effs, &dirty)

	if mgr.activeFileUpload != nil {
		t.Fatalf("expected nested synchronous upload failure to drain and release activeFileUpload, got %+v", mgr.activeFileUpload)
	}
	if queued.activeReqID != "" {
		t.Fatalf("expected queued item activeReqID cleared after synchronous failure drain, got %q", queued.activeReqID)
	}
	if queued.state != corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_FAILED && queued.phase != attPhaseWaitingReconnect {
		t.Fatalf("expected queued item to transition out of uploading after nested settle, got state=%v phase=%v", queued.state, queued.phase)
	}

	// Part B: settleCancelInput CancelIntentPromote triggers resendTrayContent -> SubmitCommand
	// which fails synchronously for an unreachable machine; nested Settled must settle the promoted Send.
	store := c.m.ensureSessionStore()
	ui := store.ensureUI(h.sessionID)
	ui.CancelIntents["req-orig"] = &screens.SessionCancelIntent{
		Kind:        screens.CancelIntentPromote,
		SourceReqID: "req-orig",
		Text:        "promote me",
		Mode:        v1.SendMode_SEND_MODE_QUEUE,
	}
	var promoteEffs []*corev1.Effect
	var promoteDirty sync.DirtyFlags
	c.drainSettledCommands([]sync.SettledCommand{}, &promoteEffs, &promoteDirty)
	// Invoke settleCancelInput directly inside an active drain via a tracked cancel_input slot.
	slotKey := "cancel_input:" + h.sessionID + ":req-orig"
	store.slotMeta[slotKey] = sessionSlotMeta{
		requestID:     "req-cancel-1",
		sessionID:     h.sessionID,
		machineID:     "m-missing",
		kind:          slotKindCancelInput,
		outgoingReqID: "req-orig",
	}
	store.slotsByReqID["req-cancel-1"] = slotKey
	ui.Commands[slotKey] = &screens.SessionCommandRecord{
		SlotKey:   slotKey,
		RequestID: "req-cancel-1",
		Busy:      true,
	}
	c.drainSettledCommands([]sync.SettledCommand{{
		RequestID: "req-cancel-1",
		SlotKey:   slotKey,
		Category:  outcome.Executed,
	}}, &promoteEffs, &promoteDirty)

	if len(ui.Outgoing) == 0 {
		t.Fatal("expected promoted outgoing record to be created")
	}
	og := ui.Outgoing[len(ui.Outgoing)-1]
	if og.State != screens.OutgoingFailed {
		t.Fatalf("expected promoted outgoing send to settle as OutgoingFailed (not stuck sending), got %v", og.State)
	}
}

func TestOutboxResendRestartsExpiredReadySibling(t *testing.T) {
	h := newAttHarness(t, false, false)
	c := h.core
	mgr := c.m.ensureAttachments()

	expiredSibling := &attItem{
		id:                "img-expired",
		kind:              corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE,
		fileName:          "a.jpg",
		displayName:       "a.jpg",
		mimeType:          "image/jpeg",
		sizeBytes:         512,
		sourceRef:         "local://a.jpg",
		preparedRef:       "local://a-prep.jpg",
		hasPrepared:       true,
		preparedOriginal:  false,
		sha256:            attTestHash(0x11),
		state:             corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY,
		phase:             attPhaseIdle,
		remoteID:          "rem-old",
		uploadedMachineID: h.machineA,
		expiresMs:         h.nowMs - 5_000, // expired while sibling B was uploading
		generation:        1,
	}
	freshSibling := &attItem{
		id:                "img-fresh",
		kind:              corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE,
		fileName:          "b.jpg",
		displayName:       "b.jpg",
		mimeType:          "image/jpeg",
		sizeBytes:         512,
		sourceRef:         "local://b.jpg",
		preparedRef:       "local://b-prep.jpg",
		hasPrepared:       true,
		preparedOriginal:  false,
		sha256:            attTestHash(0x22),
		state:             corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY,
		phase:             attPhaseIdle,
		remoteID:          "rem-new",
		uploadedMachineID: h.machineA,
		expiresMs:         h.nowMs + 600_000,
		generation:        1,
	}
	job := &attResendJob{
		newRequestID: "resend-1",
		sessionID:    h.sessionID,
		machineID:    h.machineA,
		text:         "hello",
		mode:         v1.SendMode_SEND_MODE_STEER,
		items:        []*attItem{expiredSibling, freshSibling},
	}
	mgr.resendJobs[job.newRequestID] = job

	var effs []*corev1.Effect
	c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
		c.onResendItemFinished(ctx, job.newRequestID, &effs)
	})

	if expiredSibling.remoteID != "" || expiredSibling.expiresMs != 0 {
		t.Fatalf("expected expired sibling remote state cleared, got remoteID=%q expiresMs=%d", expiredSibling.remoteID, expiredSibling.expiresMs)
	}
	if expiredSibling.state == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY {
		t.Fatalf("expected expired sibling to restart upload pipeline instead of staying READY")
	}
	if len(effs) == 0 {
		t.Fatal("expected upload pipeline effects emitted to re-upload expired sibling")
	}
}

func TestSecurityAppControllerFixes(t *testing.T) {
	t.Run("pending_persist_map", func(t *testing.T) {
		c := New()
		defer c.Close()
		sc := c.m.ensureSec()
		op1, _ := c.requestPersistEffect(secPersistCreate, "https://a.example.com", "")
		op2, _ := c.requestPersistEffect(secPersistRecovery, "https://b.example.com", "OLD-CODE")
		if len(sc.pendingPersists) != 2 {
			t.Fatalf("expected 2 concurrent pending persists, got %d", len(sc.pendingPersists))
		}
		var effs []*corev1.Effect
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			c.handleStoragePersistResult(ctx, &corev1.StoragePersistResultEvent{OpId: op1, Persisted: true})
		})
		if !sc.ui.CreateHasPersist || !sc.ui.CreateStoragePersisted {
			t.Fatal("expected first persist op handled")
		}
		if len(sc.pendingPersists) != 1 {
			t.Fatalf("expected second persist op preserved, got %d", len(sc.pendingPersists))
		}
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			c.handleStoragePersistResult(ctx, &corev1.StoragePersistResultEvent{OpId: op2, Persisted: false})
		})
		if !sc.ui.RecHasPersist || sc.ui.RecStoragePersisted {
			t.Fatal("expected second persist op handled independently")
		}
	})

	t.Run("busy_guards_bound_to_write_op", func(t *testing.T) {
		c := New()
		defer c.Close()
		sc := c.m.ensureSec()
		sc.ui.Initialized = true
		sc.ui.Status = &corev1.SecurityWorkflowStatus{
			Bootstrap:   corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY,
			IsAuthority: true,
		}
		// AccountSecurity: active write op must stay busy even when Open/Refresh complete first.
		var effs []*corev1.Effect
		var writeID, openID, refreshID uint64
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			c.handleAccountSecurityAction(ctx, &corev1.AccountSecurityAction{
				Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_RENEW_LEASE,
			})
			writeID = sc.secWriteOpID
			before := make(map[uint64]bool, len(sc.pendingActions))
			for id := range sc.pendingActions {
				before[id] = true
			}
			c.handleAccountSecurityOpen(ctx, &corev1.AccountSecurityOpenAction{})
			for id := range sc.pendingActions {
				if !before[id] {
					openID = id
					before[id] = true
				}
			}
			c.handleAccountSecurityAction(ctx, &corev1.AccountSecurityAction{
				Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_REFRESH,
			})
			refreshID = sc.secRefreshOpID
		})
		if writeID == 0 || openID == 0 || refreshID == 0 || !sc.ui.SecBusy {
			t.Fatalf("expected active write/open/refresh ops (write=%d open=%d refresh=%d busy=%v)", writeID, openID, refreshID, sc.ui.SecBusy)
		}
		// Complete Open and Refresh callbacks first.
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			sc.pendingActions[openID](ctx, &security.WorkflowResult{ID: openID, Ok: true}, nil)
			delete(sc.pendingActions, openID)
			sc.pendingActions[refreshID](ctx, &security.WorkflowResult{ID: refreshID, Ok: true}, nil)
			delete(sc.pendingActions, refreshID)
		})
		if !sc.ui.SecBusy {
			t.Fatal("expected SecBusy to stay true while write op is still in flight")
		}
		// Complete write op -> SecBusy clears.
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			sc.pendingActions[writeID](ctx, &security.WorkflowResult{ID: writeID, Ok: true}, nil)
			delete(sc.pendingActions, writeID)
		})
		if sc.ui.SecBusy {
			t.Fatal("expected SecBusy to clear once write op completes")
		}

		// Handoff: PREPARE_CODE waiting on StoragePersistResult must keep HandoffBusy=true
		// across concurrent REFRESH_CANDIDATES completion.
		c.clientCfg = &clientInitConfig{requestStoragePersist: true}
		var handoffRefreshID uint64
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			c.handleHandoffAction(ctx, &corev1.HandoffAction{
				Kind: corev1.HandoffActionKind_HANDOFF_ACTION_KIND_PREPARE_CODE,
			})
			c.handleHandoffAction(ctx, &corev1.HandoffAction{
				Kind: corev1.HandoffActionKind_HANDOFF_ACTION_KIND_REFRESH_CANDIDATES,
			})
			handoffRefreshID = sc.handoffRefreshOpID
		})
		if !sc.ui.HandoffBusy || sc.handoffWriteOpID == 0 || handoffRefreshID == 0 {
			t.Fatalf("expected HandoffBusy with active persist write and refresh (busy=%v write=%d refresh=%d)", sc.ui.HandoffBusy, sc.handoffWriteOpID, handoffRefreshID)
		}
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			sc.pendingActions[handoffRefreshID](ctx, &security.WorkflowResult{ID: handoffRefreshID, Ok: true}, nil)
			delete(sc.pendingActions, handoffRefreshID)
		})
		if !sc.ui.HandoffBusy {
			t.Fatal("expected HandoffBusy to remain true after REFRESH_CANDIDATES finishes while PREPARE_CODE persist is pending")
		}
	})

	t.Run("a_lost_connection_leaves_doubt_only_about_writes", func(t *testing.T) {
		action := func(kind corev1.AccountSecurityActionKind) func(*Core, *sync.StepContext) {
			return func(c *Core, ctx *sync.StepContext) {
				c.handleAccountSecurityAction(ctx, &corev1.AccountSecurityAction{Kind: kind})
			}
		}
		for _, tc := range []struct {
			name string
			run  func(*Core, *sync.StepContext)
			want string
		}{
			{"opening the page", func(c *Core, ctx *sync.StepContext) {
				c.handleAccountSecurityOpen(ctx, &corev1.AccountSecurityOpenAction{})
			}, ""},
			{"refreshing", action(corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_REFRESH), text.KeyConnectionNoServer},
			{"renewing", action(corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_RENEW_LEASE), text.KeySecuritySuccessIsUncertainConnectionLost},
		} {
			c := New()
			sc := c.m.ensureSec()
			sc.ui.Initialized = true
			sc.ui.Status = &corev1.SecurityWorkflowStatus{
				Bootstrap:   corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY,
				IsAuthority: true,
			}
			var effs []*corev1.Effect
			c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) { tc.run(c, ctx) })
			if len(sc.pendingActions) != 1 {
				t.Fatalf("%s: %d operations started, want 1", tc.name, len(sc.pendingActions))
			}
			c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
				for id, done := range sc.pendingActions {
					done(ctx, &security.WorkflowResult{ID: id, Uncertain: true}, text.Msg(text.KeySecuritySuccessIsUncertainConnectionLost))
				}
			})
			if got := sc.ui.SecErrorBanner.Text.GetKey(); got != tc.want || sc.ui.SecErrorBanner.Visible != (tc.want != "") {
				t.Errorf("%s: says %q (visible %v), want %q", tc.name, got, sc.ui.SecErrorBanner.Visible, tc.want)
			}
			c.Close()
		}
	})

	t.Run("modal_gen_guards", func(t *testing.T) {
		c := New()
		defer c.Close()
		sc := c.m.ensureSec()
		sc.ui.Status = &corev1.SecurityWorkflowStatus{
			Bootstrap:   corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY,
			IsAuthority: true,
		}

		// AddDevice: close during GENERATING bumps addModalGen; stale StartPairing completion
		// does not clobber modal state and cancels orphaned pairing.
		var effs []*corev1.Effect
		var startAddID uint64
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			c.handleAddDeviceOpen(ctx, &corev1.AddDeviceOpenAction{AutoStart: true})
			for id := range sc.pendingActions {
				startAddID = id
			}
		})
		if startAddID == 0 || sc.ui.AddStep != corev1.AddDeviceStep_ADD_DEVICE_STEP_GENERATING {
			t.Fatalf("expected GENERATING step with pending action, got step=%v id=%d", sc.ui.AddStep, startAddID)
		}
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			c.handleAddDeviceClose(ctx, &corev1.AddDeviceCloseAction{})
		})
		if sc.ui.AddStep != corev1.AddDeviceStep_ADD_DEVICE_STEP_IDLE || sc.ui.AddBusy {
			t.Fatalf("expected AddDeviceClose during GENERATING to reset modal, got step=%v busy=%v", sc.ui.AddStep, sc.ui.AddBusy)
		}
		beforeActions := len(sc.pendingActions)
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			sc.pendingActions[startAddID](ctx, &security.WorkflowResult{
				ID:      startAddID,
				Ok:      true,
				Pairing: &corev1.SecurityPairingInfo{PairingId: "p-orphan"},
			}, nil)
			delete(sc.pendingActions, startAddID)
		})
		if sc.ui.AddStep != corev1.AddDeviceStep_ADD_DEVICE_STEP_IDLE || sc.ui.AddPairingID != "" {
			t.Fatalf("stale StartPairing callback clobbered closed modal: step=%v pid=%q", sc.ui.AddStep, sc.ui.AddPairingID)
		}
		if len(sc.pendingActions) != beforeActions {
			// 1 deleted (startAddID) + 1 added (WorkflowCancelPairing) => count unchanged.
			t.Fatalf("expected stale StartPairing callback to cancel orphaned pairing, pendingActions=%d want %d", len(sc.pendingActions), beforeActions)
		}

		// JoinPairing: cancel while JoinPairingID == "" bumps joinModalGen and emits WorkflowCancelJoinPairing;
		// stale StartJoinPairing callback is ignored and cancels orphaned pairing.
		clear(sc.pendingActions)
		sc.ui.JoinCodeDigits = "12345678"
		sc.ui.JoinServerInput = "https://relay.example.com"
		var startJoinID uint64
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			c.startJoinPairing(ctx)
			for id := range sc.pendingActions {
				startJoinID = id
			}
		})
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			c.handleOnboardingJoinCancel(ctx)
		})
		if len(sc.pendingActions) != 2 {
			t.Fatalf("expected JoinCancel with empty PairingID to still dispatch WorkflowCancelJoinPairing, pending=%d", len(sc.pendingActions))
		}
		c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
			sc.pendingActions[startJoinID](ctx, &security.WorkflowResult{
				ID:      startJoinID,
				Ok:      true,
				Pairing: &corev1.SecurityPairingInfo{PairingId: "jp-orphan", SasEmoji: []string{"A"}},
			}, nil)
			delete(sc.pendingActions, startJoinID)
		})
		if sc.ui.JoinStep != corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM || sc.ui.JoinPairingID != "" {
			t.Fatalf("stale StartJoinPairing callback clobbered canceled join modal: step=%v pid=%q", sc.ui.JoinStep, sc.ui.JoinPairingID)
		}
	})

	t.Run("normal_exit_after_clear_security", func(t *testing.T) {
		setupClearedExit := func(t *testing.T) (*Core, uint64) {
			t.Helper()
			c := New()
			t.Cleanup(c.Close)
			sc := c.m.ensureSec()
			sc.ui.Initialized = true
			sc.ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_READY
			sc.ui.Exit = screens.SecurityExitState{
				Intent:         corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT,
				Step:           corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING,
				Confirmed:      true,
				Server:         "https://relay.example.com",
				PreserveServer: "https://relay.example.com",
			}
			var effs []*corev1.Effect
			var clearSecID uint64
			c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
				c.proceedExitClearSecurity(ctx)
				for id := range sc.pendingActions {
					clearSecID = id
				}
			})
			var cacheEffs []*corev1.Effect
			c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
				cacheEffs = sc.pendingActions[clearSecID](ctx, &security.WorkflowResult{ID: clearSecID, Ok: true}, nil)
				delete(sc.pendingActions, clearSecID)
			})
			if !sc.ui.Exit.SecurityCleared || sc.ui.Exit.CacheOpID == 0 || len(cacheEffs) == 0 {
				t.Fatalf("expected SecurityCleared=true and ClearAccountCaches emitted, got cleared=%v opID=%d", sc.ui.Exit.SecurityCleared, sc.ui.Exit.CacheOpID)
			}
			// Simulate ClearAccountCaches failure.
			c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
				c.handleAccountCachesCleared(ctx, &corev1.AccountCachesClearedEvent{
					OpId:  sc.ui.Exit.CacheOpID,
					Error: "disk_io_error",
				})
			})
			if sc.ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED {
				t.Fatalf("expected EXIT_CONFIRM_STEP_FAILED after cache clear failure, got %v", sc.ui.Exit.Step)
			}
			return c, sc.ui.Exit.CacheOpID
		}

		// Retry re-emits ClearAccountCaches directly without calling CheckExitAdvice.
		cRetry, _ := setupClearedExit(t)
		scRetry := cRetry.m.ensureSec()
		pendingBefore := len(scRetry.pendingActions)
		var retryEffs []*corev1.Effect
		cRetry.runSyncStep(&retryEffs, nil, func(ctx *sync.StepContext) {
			retryEffs = append(retryEffs, cRetry.handleExitConfirm(ctx, &corev1.ExitConfirmAction{Confirm: true})...)
		})
		if scRetry.ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || scRetry.ui.Exit.CacheOpID == 0 {
			t.Fatalf("expected retry to enter EXECUTING with new CacheOpID, got step=%v op=%d", scRetry.ui.Exit.Step, scRetry.ui.Exit.CacheOpID)
		}
		if len(scRetry.pendingActions) != pendingBefore {
			t.Fatalf("retry after SecurityCleared must NOT dispatch CheckExitAdvice/ClearSecurity, pendingActions=%d want %d", len(scRetry.pendingActions), pendingBefore)
		}
		sawCacheClear := false
		for _, eff := range retryEffs {
			if eff.GetSecurity().GetClearAccountCaches() != nil {
				sawCacheClear = true
			}
		}
		if !sawCacheClear {
			t.Fatal("expected retry to emit ClearAccountCachesEffect directly")
		}

		// Cancel/abandon after SecurityCleared executes in-place exit reset instead of stranding in READY.
		cCancel, _ := setupClearedExit(t)
		var cancelEffs []*corev1.Effect
		cCancel.runSyncStep(&cancelEffs, nil, func(ctx *sync.StepContext) {
			cancelEffs = append(cancelEffs, cCancel.handleExitConfirm(ctx, &corev1.ExitConfirmAction{Confirm: false})...)
		})
		if cCancel.m.ensureSec().ui.Stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING {
			t.Fatalf("expected cancel after SecurityCleared to reset to ONBOARDING, got %v", cCancel.m.ensureSec().ui.Stage)
		}
	})
}

func TestScheduleFrozenSlotAndFormEditGuards(t *testing.T) {
	c, _ := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	// Seed a task and open an edit form.
	ss := ensureSchedState(c.m.state)
	snap := ensureSchedMachine(ss, "m-1")
	snap.Live = true
	snap.HasFetchedOnce = true

	// Open create-new form to test frozen/busy edit guards.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633601000,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
				MachineId: "m-1",
			},
		}}},
	})
	formKey := ss.ActiveFormKey
	form := ss.Forms[formKey]
	if form == nil {
		t.Fatal("expected active create form")
	}
	form.ProjectKey = "/orig"
	form.MachineID = "m-1"
	form.Config.MachineID = "m-1"
	form.Config.Agent = v1.Agent_AGENT_CODEX
	form.Config.Model = "m-orig"

	// Mark form mutation frozen: all Select* actions must be ignored and submitSchedTaskMutation must not overwrite frozenSchedOps.
	mut := ensureSchedMutation(ss, "form:"+formKey)
	mut.Frozen = true
	origCmd := &v1.Command{Kind: &v1.Command_Schedule{Schedule: &v1.ScheduleRequest{Operation: "create"}}}
	c.m.frozenSchedOps["schedule_create:"+formKey] = frozenSchedOp{machineID: "m-1", cmd: origCmd}

	var effs []*corev1.Effect
	c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
		c.handleScheduleFormSelectProject(ctx, &corev1.ScheduleFormSelectProjectAction{FormKey: formKey, ProjectKey: "/changed", MachineId: "m-2"})
		c.handleScheduleFormSelectMachine(ctx, &corev1.ScheduleFormStringAction{FormKey: formKey, Value: "m-2"})
		c.handleScheduleFormSelectAgent(ctx, &corev1.ScheduleFormSelectAgentAction{FormKey: formKey, Agent: v1.Agent_AGENT_CLAUDE})
		newModel := "m-new"
		c.handleScheduleFormSelectModel(&corev1.ScheduleFormSelectModelAction{FormKey: formKey, Model: &newModel})
		c.submitSchedTaskMutation(ctx, "schedule_create:"+formKey, "form:"+formKey, "m-1", "", formKey, "create", cmdKindScheduleCreate, &v1.Command{
			Kind: &v1.Command_Schedule{Schedule: &v1.ScheduleRequest{Operation: "overwrite"}},
		})
	})

	if form.ProjectKey != "/orig" || form.MachineID != "m-1" || form.Config.Agent != v1.Agent_AGENT_CODEX || form.Config.Model != "m-orig" {
		t.Fatalf("frozen form was mutated: proj=%q mac=%q agent=%v model=%q", form.ProjectKey, form.MachineID, form.Config.Agent, form.Config.Model)
	}
	if gotOp := c.m.frozenSchedOps["schedule_create:"+formKey].cmd.GetSchedule().GetOperation(); gotOp != "create" {
		t.Fatalf("submitSchedTaskMutation overwrote frozen slot command: got %q", gotOp)
	}

	// Even when editable, SelectMachine must reject non-CREATE_NEW modes.
	mut.Frozen = false
	form.Mode = corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TARGET
	c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
		c.handleScheduleFormSelectMachine(ctx, &corev1.ScheduleFormStringAction{FormKey: formKey, Value: "m-2"})
	})
	if form.MachineID != "m-1" {
		t.Fatalf("expected SelectMachine ignored in EDIT_TARGET mode, got machine=%q", form.MachineID)
	}
}

func TestAbandonedCommandDoesNotClobberOrLeakSlotsByReqID(t *testing.T) {
	h := newAttHarness(t, false, false)
	c := h.core

	// Part A: CreateSession abandoned -> late settle of old RequestID ignored.
	key := h.project
	d := c.m.ensureDraft(key)
	d.Config.MachineID = h.machineA
	d.Config.Cwd = key
	d.Config.Agent = v1.Agent_AGENT_CODEX
	d.ConfigInitialized = true
	d.Prompt = "hello"
	d.Busy = true
	d.ActiveStartRequestID = "req-create-old"
	c.m.pendingCmdMeta["req-create-old"] = cmdMeta{kind: cmdKindCreateSession, machineID: h.machineA, projectKey: key}

	var effs []*corev1.Effect
	c.runSyncStep(&effs, nil, func(ctx *sync.StepContext) {
		c.abandonNewSessionStart(ctx, key)
	})
	if _, exists := c.m.pendingCmdMeta["req-create-old"]; exists {
		t.Fatal("expected abandonNewSessionStart to delete pendingCmdMeta entry")
	}
	// Late settle with matching SlotKey arrives after abandon.
	var lateEffs []*corev1.Effect
	var lateDirty sync.DirtyFlags
	c.drainSettledCommands([]sync.SettledCommand{{
		RequestID: "req-create-old",
		SlotKey:   "create_session:" + key,
		MachineID: h.machineA,
		Category:  outcome.Executed,
		Result:    &v1.CommandResult{Kind: &v1.CommandResult_CreateSession{CreateSession: &v1.CreateSessionResponse{Session: &v1.Session{Id: "s-late"}}}},
	}}, &lateEffs, &lateDirty)
	for _, eff := range lateEffs {
		if eff.GetLifecycle().GetNavigate() != nil {
			t.Fatal("abandoned CreateSession late settle must NOT emit Navigate effect")
		}
	}
	if d.ResetOnNextOpen {
		t.Fatal("abandoned CreateSession late settle must NOT mutate draft state")
	}

	// Part B: SessionAbandonCommand cleans slotsByReqID and late settle does not clobber resubmitted slot.
	store := c.m.ensureSessionStore()
	ui := store.ensureUI(h.sessionID)
	slotKey := "rename:" + h.sessionID
	store.slotMeta[slotKey] = sessionSlotMeta{requestID: "req-slot-1", sessionID: h.sessionID, machineID: h.machineA}
	store.slotsByReqID["req-slot-1"] = slotKey
	ui.Commands[slotKey] = &screens.SessionCommandRecord{SlotKey: slotKey, RequestID: "req-slot-1", Busy: true}

	c.Dispatch(&corev1.Event{
		NowMs: h.nowMs,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionAbandonCommand{
			SessionAbandonCommand: &corev1.SessionSlotAction{SessionId: h.sessionID, SlotKey: slotKey},
		}}},
	})
	if _, leaked := store.slotsByReqID["req-slot-1"]; leaked {
		t.Fatal("expected SessionAbandonCommand to remove req-slot-1 from slotsByReqID")
	}

	// Re-submit same slot with req-slot-2, then deliver stale settlement for req-slot-1.
	store.slotMeta[slotKey] = sessionSlotMeta{requestID: "req-slot-2", sessionID: h.sessionID, machineID: h.machineA}
	store.slotsByReqID["req-slot-2"] = slotKey
	ui.Commands[slotKey] = &screens.SessionCommandRecord{
		SlotKey:   slotKey,
		RequestID: "req-slot-2",
		Busy:      true,
		Status:    corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING,
	}
	c.drainSettledCommands([]sync.SettledCommand{{
		RequestID: "req-slot-1",
		SlotKey:   slotKey,
		Category:  outcome.Rejected,
		ErrorCode: "old_err",
	}}, &lateEffs, &lateDirty)

	rec := ui.Commands[slotKey]
	if rec == nil || !rec.Busy || rec.RequestID != "req-slot-2" || rec.ErrorCode != "" {
		t.Fatalf("stale settlement clobbered active slot command: %+v", rec)
	}
	if _, leaked := store.slotsByReqID["req-slot-1"]; leaked {
		t.Fatal("expected stale req-slot-1 deleted from slotsByReqID")
	}
}

func TestSettingsAndModelsRequestIDAndRevisionGuards(t *testing.T) {
	c := New()
	defer c.Close()

	// 1. ModelsCacheEntry ActiveReqID rejects stale response even after newer request has settled.
	mk := screens.MachineAgentKey{MachineID: "m-1", Agent: v1.Agent_AGENT_CODEX}
	c.m.state.MachineModels[mk] = &screens.ModelsCacheEntry{ActiveReqID: "req-m-new", Loading: true}
	c.m.pendingCmdMeta["req-m-new"] = cmdMeta{kind: cmdKindListModels, machineID: "m-1", agent: v1.Agent_AGENT_CODEX}
	c.m.pendingCmdMeta["req-m-old"] = cmdMeta{kind: cmdKindListModels, machineID: "m-1", agent: v1.Agent_AGENT_CODEX}

	var effs []*corev1.Effect
	var dirty sync.DirtyFlags
	c.drainSettledCommands([]sync.SettledCommand{
		{
			RequestID: "req-m-new",
			Category:  outcome.Executed,
			Result:    &v1.CommandResult{Kind: &v1.CommandResult_ListModels{ListModels: &v1.ListModelsResponse{DefaultModel: "new-model"}}},
		},
		{
			RequestID: "req-m-old",
			Category:  outcome.Executed,
			Result:    &v1.CommandResult{Kind: &v1.CommandResult_ListModels{ListModels: &v1.ListModelsResponse{DefaultModel: "old-model"}}},
		},
	}, &effs, &dirty)
	if got := c.m.state.MachineModels[mk].Response.GetDefaultModel(); got != "new-model" {
		t.Fatalf("stale ListModels clobbered newer result: got %q want %q", got, "new-model")
	}

	// 2. GetSettings & UpdateSettings reject older non-zero Revision and mismatched RequestID.
	c.m.state.MachineSettings["m-1"] = &screens.SettingsCacheEntry{
		ActiveReqID: "req-gs-2",
		Settings:    &v1.DaemonSettings{Revision: 10, DefaultModel: "rev10"},
		Loaded:      true,
	}
	me := c.m.ensureSettings().EnsureMachine("m-1")
	me.ActiveSaveReqID = "req-us-2"
	me.SavePending = true
	c.m.pendingCmdMeta["req-gs-2"] = cmdMeta{kind: cmdKindGetSettings, machineID: "m-1"}
	c.m.pendingCmdMeta["req-us-1"] = cmdMeta{kind: cmdKindUpdateSettings, machineID: "m-1"}
	c.drainSettledCommands([]sync.SettledCommand{
		{
			RequestID: "req-gs-2",
			Category:  outcome.Executed,
			Result:    &v1.CommandResult{Kind: &v1.CommandResult_GetSettings{GetSettings: &v1.GetSettingsResponse{Settings: &v1.DaemonSettings{Revision: 8, DefaultModel: "stale-rev8"}}}},
		},
		{
			RequestID: "req-us-1",
			Category:  outcome.Rejected,
			ErrorCode: "stale_error",
		},
	}, &effs, &dirty)
	if got := c.m.state.MachineSettings["m-1"].Settings.GetDefaultModel(); got != "rev10" {
		t.Fatalf("older revision GetSettings clobbered newer settings: got %q want %q", got, "rev10")
	}
	if !me.SavePending || me.SaveError != nil {
		t.Fatalf("stale UpdateSettings RequestID clobbered active save: pending=%v err=%v", me.SavePending, me.SaveError)
	}

	// 3. ToggleMachineAgent blocks duplicate while ToggleSaving[agent] is true and ignores stale RequestID.
	h := newAttHarness(t, false, false)
	hc := h.core
	mac := hc.m.findMachine(h.machineA)
	mac.Meta.Capabilities.CliSwitches = true
	mac.Meta.Agents = []*v1.AgentInfo{
		{Agent: v1.Agent_AGENT_CLAUDE},
		{Agent: v1.Agent_AGENT_CODEX},
	}
	b1 := hc.Dispatch(&corev1.Event{
		NowMs: h.nowMs,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ToggleMachineAgent{
			ToggleMachineAgent: &corev1.ToggleMachineAgentEvent{MachineId: h.machineA, Agent: v1.Agent_AGENT_CODEX, Enabled: false},
		}}},
	})
	b2 := hc.Dispatch(&corev1.Event{
		NowMs: h.nowMs + 10,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ToggleMachineAgent{
			ToggleMachineAgent: &corev1.ToggleMachineAgentEvent{MachineId: h.machineA, Agent: v1.Agent_AGENT_CODEX, Enabled: false},
		}}},
	})
	countDispatch := func(b *corev1.EffectBatch) int {
		n := 0
		for _, e := range b.GetEffects() {
			if e.GetTransport().GetDispatchCommand() != nil {
				n++
			}
		}
		return n
	}
	if countDispatch(b1) != 1 || countDispatch(b2) != 0 {
		t.Fatalf("expected first toggle to dispatch once and duplicate while saving to be blocked (b1=%d b2=%d)", countDispatch(b1), countDispatch(b2))
	}
	hme := hc.m.ensureSettings().EnsureMachine(h.machineA)
	activeToggleReq := hme.ActiveToggleReqID[v1.Agent_AGENT_CODEX]
	hc.m.pendingCmdMeta["req-toggle-stale"] = cmdMeta{kind: cmdKindToggleMachineAgent, machineID: h.machineA, agent: v1.Agent_AGENT_CODEX}
	hc.drainSettledCommands([]sync.SettledCommand{{
		RequestID: "req-toggle-stale",
		Category:  outcome.Rejected,
		ErrorCode: "stale",
	}}, &effs, &dirty)
	if !hme.ToggleSaving[v1.Agent_AGENT_CODEX] || hme.ActiveToggleReqID[v1.Agent_AGENT_CODEX] != activeToggleReq {
		t.Fatalf("stale toggle settlement cleared active ToggleSaving guard")
	}
}

func TestDraftClearWhileLoadingPendingSendReleaseAndFrozenCreateReplay(t *testing.T) {
	h := newAttHarness(t, true, true)
	c := h.core
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: h.sessionID}

	// 1. DraftClearAll while loadState == draftLoadLoading prevents resurrection on read result.
	d := c.ensureDraftState(scope)
	d.loadState = draftLoadLoading
	d.activeLoadOpID = 77

	clearBatch := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftClearAll{
			DraftClearAll: &corev1.DraftClearAllAction{},
		}}},
	})
	sawClearAll := false
	for _, eff := range clearBatch.GetEffects() {
		if eff.GetMedia().GetDraftStorageClearAll() != nil {
			sawClearAll = true
		}
	}
	if !sawClearAll {
		t.Fatal("expected DraftClearAll during loading to schedule DraftStorageClearAll")
	}
	d = c.ensureDraftState(scope)
	rawDisk := mustMarshal(&corev1.PersistedDraftRecord{Text: "resurrected text"})
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftStorageReadResult{
			DraftStorageReadResult: &corev1.DraftStorageReadResultEvent{
				OpId:  77,
				Found: true,
				Data:  rawDisk,
			},
		}}},
	})
	if d.text != "" {
		t.Fatalf("expected canceled load read result ignored, got resurrected text %q", d.text)
	}

	// 2. onPreSendOutboxWriteResult releases pendingSend.items local refs on write failure.
	d.sending = true
	d.pendingSend = &attPendingSend{
		writeOpID: 91,
		outboxKey: "outbox-91",
		machineID: h.machineA,
		items: []*attItem{{
			id:          "snap-1",
			sourceRef:   "local://pending-only-src",
			preparedRef: "local://pending-only-prep",
		}},
	}
	c.m.attachments.draftWriteOps[91] = attWriteOpMeta{
		kind:      attWriteKindPreSendOutbox,
		draftKey:  d.key,
		sessionID: h.sessionID,
		outboxKey: "outbox-91",
	}
	failBatch := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftStorageWriteResult{
			DraftStorageWriteResult: &corev1.DraftStorageWriteResultEvent{
				OpId:      91,
				Ok:        false,
				ErrorKind: corev1.AttachmentIOErrorKind_ATTACHMENT_IO_ERROR_KIND_UNSPECIFIED,
			},
		}}},
	})
	released := map[string]bool{}
	for _, eff := range failBatch.GetEffects() {
		if rel := eff.GetMedia().GetAttachmentReleaseLocal(); rel != nil {
			for _, ref := range rel.Refs {
				released[ref] = true
			}
		}
	}
	if !released["local://pending-only-src"] || !released["local://pending-only-prep"] {
		t.Fatalf("expected pendingSend local refs released on pre-send outbox failure, got %v", released)
	}

	// 3. Frozen CreateSession retry skips prepareNewSessionAttachments and preserves start protection.
	newScope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: h.project}
	newAttDraft := c.ensureDraftState(newScope)
	newAttDraft.loadState = draftLoadLoaded
	newAttDraft.activated = true
	newAttDraft.text = "start prompt"
	newAttDraft.items = []*attItem{{
		id:                "att-start-1",
		kind:              corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE,
		fileName:          "pic.jpg",
		displayName:       "pic.jpg",
		mimeType:          "image/jpeg",
		sizeBytes:         512,
		sourceRef:         "local://pic.jpg",
		preparedRef:       "local://pic-prep.jpg",
		hasPrepared:       true,
		sha256:            attTestHash(0x33),
		state:             corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY,
		phase:             attPhaseIdle,
		remoteID:          "rem-start-1",
		transferID:        "tr-keep",
		uploadedMachineID: h.machineA,
		expiresMs:         h.nowMs + 60_000,
		generation:        1,
	}}
	nd := c.m.ensureDraft(h.project)
	nd.Config.MachineID = h.machineA
	nd.Config.Cwd = h.project
	nd.Config.Agent = v1.Agent_AGENT_CODEX
	nd.ConfigInitialized = true
	nd.Prompt = "start prompt"
	b1 := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSubmit{
			NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: h.project},
		}}},
	})
	var dc1 *corev1.DispatchCommandEffect
	for _, eff := range b1.GetEffects() {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RequestId == nd.ActiveStartRequestID {
			dc1 = dc
		}
	}
	if dc1 == nil {
		t.Fatal("expected first CreateSession dispatch")
	}
	firstReqID := dc1.RequestId
	// Settle the first attempt as unknown (freezing the slot), then expire the attachment TTL.
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:   dc1.RequestId,
				AttemptId:   dc1.AttemptId,
				Source:      corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				OuterReason: "timeout",
			},
		}}},
	})
	if !nd.Frozen || !c.m.sync.HasFrozenAttempt("create_session:"+h.project) {
		t.Fatalf("precondition failed: expected frozen create_session attempt (draft.Frozen=%v sync=%v)", nd.Frozen, c.m.sync.HasFrozenAttempt("create_session:"+h.project))
	}
	// Expire the draft attachment TTL: if retry wrongly ran prepareNewSessionAttachments, it would block!
	newAttDraft.items[0].expiresMs = h.nowMs - 1
	// Retry unmodified frozen CreateSession: must replay the exact frozen firstReqID and preserve newSessionStarts protection.
	b2 := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSubmit{
			NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: h.project},
		}}},
	})
	var retryReqID string
	for _, eff := range b2.GetEffects() {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RequestId == nd.ActiveStartRequestID {
			retryReqID = dc.RequestId
		}
	}
	if retryReqID != firstReqID {
		t.Fatalf("expected frozen CreateSession retry to replay RequestID %q, got %q", firstReqID, retryReqID)
	}
	if st := c.m.attachments.newSessionStarts[h.project]; st == nil || len(st.transfers) != 1 || st.transfers[0].transferID != "tr-keep" {
		t.Fatalf("expected frozen CreateSession retry to preserve existing start transfer protection, got %+v", st)
	}
}

func TestSessionScreenRendersOnDeviceRename(t *testing.T) {
	c := New()
	defer c.Close()

	// Dirty domDevices directly via SyncDevices result / rename domain and verify SCREEN_TARGET_SESSION is rendered.
	effs := c.appendRenderEffect(nil, sync.DirtyFlags{Devices: true})
	var rendered []corev1.ScreenTarget
	for _, eff := range effs {
		if r := eff.GetLifecycle().GetRender(); r != nil {
			rendered = append(rendered, r.Screens...)
		}
	}
	if !slices.Contains(rendered, corev1.ScreenTarget_SCREEN_TARGET_SESSION) {
		t.Fatalf("expected domDevices dirty to trigger SCREEN_TARGET_SESSION render, got %v", rendered)
	}
}

func TestDeterministicSharedFileClearOrderAndDraftForgetSession(t *testing.T) {
	// 1. handleDraftForgetSession releases pendingSend local refs and marks draft dirty.
	h := newAttHarness(t, true, true)
	c := h.core
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: h.sessionID}
	d := c.ensureDraftState(scope)
	d.pendingSend = &attPendingSend{
		writeOpID: 55,
		items: []*attItem{{
			id:        "ps-item",
			sourceRef: "local://forget-pending-src",
		}},
	}
	batch := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftForgetSession{
			DraftForgetSession: &corev1.DraftForgetSessionAction{SessionId: h.sessionID},
		}}},
	})
	sawRel := false
	sawDraftRender := false
	for _, eff := range batch.GetEffects() {
		if rel := eff.GetMedia().GetAttachmentReleaseLocal(); rel != nil && slices.Contains(rel.Refs, "local://forget-pending-src") {
			sawRel = true
		}
		if r := eff.GetLifecycle().GetRender(); r != nil && slices.Contains(r.Screens, corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT) {
			sawDraftRender = true
		}
	}
	if !sawRel {
		t.Fatal("expected DraftForgetSession to release pendingSend local refs")
	}
	if !sawDraftRender {
		t.Fatal("expected DraftForgetSession to mark draft screen dirty via markDraftDirty")
	}

	// 2. handleSharedFileClearAll emits timer cancellations in deterministic sorted order.
	runClearOrder := func() []string {
		c2 := New()
		defer c2.Close()
		mgr := c2.m.ensureSharedFiles()
		var setupEffs []*corev1.Effect
		keys := []sfKey{
			{sessionID: "s-b", fileID: "f-2"},
			{sessionID: "s-a", fileID: "f-2"},
			{sessionID: "s-b", fileID: "f-1"},
			{sessionID: "s-a", fileID: "f-1"},
		}
		c2.runSyncStep(&setupEffs, nil, func(ctx *sync.StepContext) {
			for _, k := range keys {
				entry := &sfEntry{
					key:    k,
					status: sharedfiles.TransferStatusDownloading,
					phase:  sfPhaseWaitingReconnect,
				}
				mgr.entries[k] = entry
				enterBlobReconnectWait(ctx, c2.m.sync, &entry.reconnect, false, corev1.TimerKind_TIMER_KIND_SHARED_FILE_RECONNECT, k.timerKey())
			}
		})
		var clearEffs []*corev1.Effect
		c2.runSyncStep(&clearEffs, nil, func(ctx *sync.StepContext) {
			clearEffs = append(clearEffs, c2.handleSharedFileClearAll(ctx)...)
		})
		var canceled []string
		for _, eff := range clearEffs {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_SHARED_FILE_RECONNECT {
				canceled = append(canceled, ct.Key)
			}
		}
		return canceled
	}
	wantOrder := []string{
		(sfKey{sessionID: "s-a", fileID: "f-1"}).timerKey(),
		(sfKey{sessionID: "s-a", fileID: "f-2"}).timerKey(),
		(sfKey{sessionID: "s-b", fileID: "f-1"}).timerKey(),
		(sfKey{sessionID: "s-b", fileID: "f-2"}).timerKey(),
	}
	for i := 0; i < 8; i++ {
		if got := runClearOrder(); !slices.Equal(got, wantOrder) {
			t.Fatalf("iteration %d: expected deterministic cancel order %v, got %v", i, wantOrder, got)
		}
	}
}
