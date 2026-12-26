package app

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/attachments"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestSwarmHelpersAndSlashWarning(t *testing.T) {
	if got := screens.FormatSwarmPrompt("fix auth tests"); got != "/swarm fix auth tests" {
		t.Fatalf("FormatSwarmPrompt = %q", got)
	}
	if got := screens.FormatSwarmPrompt("/swarm fix auth tests"); got != "/swarm fix auth tests" {
		t.Fatalf("FormatSwarmPrompt double prefix = %q", got)
	}
	if got := screens.FormatSwarmPrompt("  /swarm\nfix auth"); got != "/swarm\nfix auth" {
		t.Fatalf("FormatSwarmPrompt multiline existing = %q", got)
	}
	if got := screens.FormatSwarmPrompt("\n/swarm fix auth"); got != "/swarm fix auth" {
		t.Fatalf("FormatSwarmPrompt leading newline existing = %q", got)
	}
	if got := screens.FormatSwarmPrompt("   "); got != "/swarm" {
		t.Fatalf("FormatSwarmPrompt empty = %q", got)
	}

	agyAllowed := screens.PromptSlashCommandsFor(v1.Agent_AGENT_ANTIGRAVITY, true)
	for _, noWarn := range []string{"/swarm fix tests", "/swarm", "/plan design api", "/boost check perf", "/learn remember this", "hello"} {
		if screens.NeedsSlashWarning(noWarn, agyAllowed) {
			t.Errorf("NeedsSlashWarning(%q, agyAllowed) = true, want false", noWarn)
		}
	}
	for _, warn := range []string{"/swarm board", "/swarm board --channel ops", "/plan", "/mcp", "/model", "/clear"} {
		if !screens.NeedsSlashWarning(warn, agyAllowed) {
			t.Errorf("NeedsSlashWarning(%q, agyAllowed) = false, want true", warn)
		}
	}
	agyNoSwarm := screens.PromptSlashCommandsFor(v1.Agent_AGENT_ANTIGRAVITY, false)
	if !screens.NeedsSlashWarning("/swarm fix tests", agyNoSwarm) {
		t.Error("NeedsSlashWarning(/swarm) should warn when agy_swarm capability is absent")
	}
	codexAllowed := screens.PromptSlashCommandsFor(v1.Agent_AGENT_CODEX, true)
	if !screens.NeedsSlashWarning("/swarm fix tests", codexAllowed) {
		t.Error("NeedsSlashWarning(/swarm) should warn on Codex")
	}
}

func TestNewSessionSwarmToggleAndSubmit(t *testing.T) {
	proj := "/work/app"
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("mac-a", true, 0, &v1.MachineMeta{
			Hostname:        "Mac A",
			ProtocolVersion: sync.PeerVersion,
			Capabilities:    &v1.MachineCapabilities{AgySwarm: true},
			Agents: []*v1.AgentInfo{
				{Agent: v1.Agent_AGENT_CODEX, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
				{Agent: v1.Agent_AGENT_ANTIGRAVITY, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
			},
		}),
		testrelay.DemoMachine("mac-old", true, 0, &v1.MachineMeta{
			Hostname:        "Mac Old",
			ProtocolVersion: sync.PeerVersion,
			Agents: []*v1.AgentInfo{
				{Agent: v1.Agent_AGENT_ANTIGRAVITY, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
			},
		}),
	}, []*corev1.DemoSession{
		testrelay.DemoSession("s-seed", "mac-a", 1, 1000, 1000, &v1.Session{
			Id:     "s-seed",
			Cwd:    proj,
			Agent:  v1.Agent_AGENT_ANTIGRAVITY,
			Status: v1.SessionStatus_SESSION_STATUS_IDLE,
		}, nil),
	})
	defer c.Close()

	c.Dispatch(&corev1.Event{NowMs: 2000, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{
		Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: proj}},
	}}})
	c.Dispatch(&corev1.Event{NowMs: 2001, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{
		Event: &corev1.NavigationEvent_NewSessionSelectMachine{NewSessionSelectMachine: &corev1.NewSessionSelectMachineAction{MachineId: "mac-a"}},
	}}})
	c.Dispatch(&corev1.Event{NowMs: 2002, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{
		Event: &corev1.NavigationEvent_NewSessionSelectAgent{NewSessionSelectAgent: &corev1.NewSessionSelectAgentAction{Agent: v1.Agent_AGENT_ANTIGRAVITY}},
	}}})

	viewNS := func() *corev1.NewSessionViewModel {
		t.Helper()
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: proj}}})
		if err != nil {
			t.Fatalf("View(NewSession): %v", err)
		}
		return vm.GetNewSession()
	}

	vm := viewNS()
	if !vm.SupportsSwarm || vm.SwarmEnabled {
		t.Fatalf("initial agy new session: SupportsSwarm=%v SwarmEnabled=%v, want true/false", vm.SupportsSwarm, vm.SwarmEnabled)
	}

	// Toggle Swarm ON.
	c.Dispatch(&corev1.Event{NowMs: 2003, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{
		Event: &corev1.NavigationEvent_NewSessionSetSwarm{NewSessionSetSwarm: &corev1.NewSessionSetSwarmAction{ProjectKey: proj, Enabled: true}},
	}}})
	vm = viewNS()
	if !vm.SwarmEnabled || vm.GetPromptPlaceholder().GetKey() != "new_session.swarm_placeholder" {
		t.Fatalf("enabled swarm vm: SwarmEnabled=%v placeholder=%v", vm.SwarmEnabled, vm.GetPromptPlaceholder())
	}

	// Switching to Codex resets SwarmEnabled to false and hides toggle.
	c.Dispatch(&corev1.Event{NowMs: 2004, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{
		Event: &corev1.NavigationEvent_NewSessionSelectAgent{NewSessionSelectAgent: &corev1.NewSessionSelectAgentAction{Agent: v1.Agent_AGENT_CODEX}},
	}}})
	vm = viewNS()
	if vm.SupportsSwarm || vm.SwarmEnabled {
		t.Fatalf("codex new session: SupportsSwarm=%v SwarmEnabled=%v, want false/false", vm.SupportsSwarm, vm.SwarmEnabled)
	}

	// Switch back to Antigravity, re-enable Swarm, set prompt, submit -> CreateSessionRequest.Prompt has "/swarm ".
	c.Dispatch(&corev1.Event{NowMs: 2005, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{
		Event: &corev1.NavigationEvent_NewSessionSelectAgent{NewSessionSelectAgent: &corev1.NewSessionSelectAgentAction{Agent: v1.Agent_AGENT_ANTIGRAVITY}},
	}}})
	c.Dispatch(&corev1.Event{NowMs: 2006, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{
		Event: &corev1.NavigationEvent_NewSessionSetSwarm{NewSessionSetSwarm: &corev1.NewSessionSetSwarmAction{ProjectKey: proj, Enabled: true}},
	}}})
	c.Dispatch(&corev1.Event{NowMs: 2007, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{
			Scope: &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: proj},
			Text:  "refactor parser and tests",
		}},
	}}})
	effs := c.Dispatch(&corev1.Event{NowMs: 2008, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{
		Event: &corev1.NavigationEvent_NewSessionSubmit{NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: proj}},
	}}})
	dcs, cmds := decodeDispatchedCommands(t, effs)
	var gotPrompt string
	var createDC *corev1.DispatchCommandEffect
	for i, cmd := range cmds {
		if cs := cmd.GetCreateSession(); cs != nil {
			gotPrompt = cs.GetPrompt()
			createDC = dcs[i]
		}
	}
	if gotPrompt != "/swarm refactor parser and tests" {
		t.Fatalf("CreateSession.Prompt = %q, want %q", gotPrompt, "/swarm refactor parser and tests")
	}
	// Settling CreateSession OK resets SwarmEnabled to false (one-shot).
	settleCommandOK(c, 2009, createDC, &v1.CommandResult{
		Outcome: "executed",
		Kind:    &v1.CommandResult_CreateSession{CreateSession: &v1.CreateSessionResponse{Session: &v1.Session{Id: "s-created", Cwd: proj, Agent: v1.Agent_AGENT_ANTIGRAVITY}}},
	})
	if viewNS().SwarmEnabled {
		t.Fatal("expected SwarmEnabled to reset after CreateSession succeeded")
	}

	// Machine without agy_swarm capability hides toggle.
	c.Dispatch(&corev1.Event{NowMs: 2010, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{
		Event: &corev1.NavigationEvent_NewSessionSelectMachine{NewSessionSelectMachine: &corev1.NewSessionSelectMachineAction{MachineId: "mac-old"}},
	}}})
	vm = viewNS()
	if vm.SupportsSwarm || vm.SwarmEnabled {
		t.Fatalf("old machine new session: SupportsSwarm=%v SwarmEnabled=%v, want false/false", vm.SupportsSwarm, vm.SwarmEnabled)
	}
}

func TestSessionComposerSwarmOneShotAndSlashSuppression(t *testing.T) {
	sid := "s-agy-swarm"
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("m-on", true, 0, &v1.MachineMeta{
			Hostname:        "DevBox",
			ProtocolVersion: sync.PeerVersion,
			Capabilities:    &v1.MachineCapabilities{AgySwarm: true},
			Agents: []*v1.AgentInfo{
				{Agent: v1.Agent_AGENT_ANTIGRAVITY, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
			},
		}),
	}, []*corev1.DemoSession{
		testrelay.DemoSession(sid, "m-on", 1, 1000, 1000, &v1.Session{
			Id:     sid,
			Cwd:    "/work/app",
			Agent:  v1.Agent_AGENT_ANTIGRAVITY,
			Status: v1.SessionStatus_SESSION_STATUS_IDLE,
		}, nil),
	})
	defer c.Close()

	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid}
	c.Dispatch(&corev1.Event{NowMs: 2000, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftOpen{DraftOpen: &corev1.DraftOpenAction{Scope: scope, MachineId: "m-on"}},
	}}})

	viewComp := func() *corev1.SessionComposerView {
		t.Helper()
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
		if err != nil {
			t.Fatalf("View(Session): %v", err)
		}
		return vm.GetSession().GetComposer()
	}

	comp := viewComp()
	if !comp.SupportsSwarm || comp.SwarmEnabled {
		t.Fatalf("initial agy composer: SupportsSwarm=%v SwarmEnabled=%v, want true/false", comp.SupportsSwarm, comp.SwarmEnabled)
	}

	// Typing "/" -> "/swarm check logs" -> "/swarm board" -> "/plan" -> "/plan api"
	// updates ShowSlashWarning and emits SCREEN_TARGET_SESSION renders on every flip.
	effSlash := c.Dispatch(&corev1.Event{NowMs: 2000, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "/"}},
	}}})
	if !batchHasRenderTarget(effSlash, corev1.ScreenTarget_SCREEN_TARGET_SESSION) || !viewComp().ShowSlashWarning {
		t.Fatal("expected SESSION render and ShowSlashWarning=true for /")
	}
	effSwarm := c.Dispatch(&corev1.Event{NowMs: 2001, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "/swarm check logs"}},
	}}})
	if !batchHasRenderTarget(effSwarm, corev1.ScreenTarget_SCREEN_TARGET_SESSION) || viewComp().ShowSlashWarning {
		t.Fatal("expected SESSION render and ShowSlashWarning=false for /swarm check logs")
	}
	effBoard := c.Dispatch(&corev1.Event{NowMs: 2002, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "/swarm board"}},
	}}})
	if !batchHasRenderTarget(effBoard, corev1.ScreenTarget_SCREEN_TARGET_SESSION) || !viewComp().ShowSlashWarning {
		t.Fatal("expected SESSION render and ShowSlashWarning=true for /swarm board")
	}

	// Enable one-shot Swarm toggle, type plain text, send -> sends "/swarm ..." and resets SwarmEnabled to false.
	c.Dispatch(&corev1.Event{NowMs: 2003, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "split work across two workers"}},
	}}})
	c.Dispatch(&corev1.Event{NowMs: 2004, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{
		Event: &corev1.SessionEvent_SessionSetSwarm{SessionSetSwarm: &corev1.SessionSetSwarmAction{SessionId: sid, Enabled: true}},
	}}})
	comp = viewComp()
	if !comp.SwarmEnabled || comp.GetPlaceholder().GetKey() != "composer.swarm_placeholder" {
		t.Fatalf("expected SwarmEnabled=true and swarm placeholder, got enabled=%v placeholder=%v", comp.SwarmEnabled, comp.GetPlaceholder())
	}
	effs := c.Dispatch(&corev1.Event{NowMs: 2005, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftSendSession{DraftSendSession: &corev1.DraftSendSessionAction{SessionId: sid, Mode: v1.SendMode_SEND_MODE_STEER}},
	}}})
	_, cmds := decodeDispatchedCommands(t, effs)
	var sent string
	for _, cmd := range cmds {
		if sr := cmd.GetSend(); sr != nil {
			sent = sr.GetText()
		}
	}
	if sent != "/swarm split work across two workers" {
		t.Fatalf("sent text = %q, want %q", sent, "/swarm split work across two workers")
	}
	if viewComp().SwarmEnabled {
		t.Fatal("expected SwarmEnabled to reset to false after one-shot send")
	}
}

func TestSessionSwarmAttachmentSendClearsDraftAndPreservesOnOutboxFailure(t *testing.T) {
	sid := "s-agy-att-swarm"
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("m-on", true, 0, &v1.MachineMeta{
			Hostname:        "DevBox",
			ProtocolVersion: sync.PeerVersion,
			Capabilities:    &v1.MachineCapabilities{AgySwarm: true, ImageUpload: true},
			Agents: []*v1.AgentInfo{
				{Agent: v1.Agent_AGENT_ANTIGRAVITY, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
			},
		}),
	}, []*corev1.DemoSession{
		testrelay.DemoSession(sid, "m-on", 1, 1000, 1000, &v1.Session{
			Id:     sid,
			Cwd:    "/work/app",
			Agent:  v1.Agent_AGENT_ANTIGRAVITY,
			Status: v1.SessionStatus_SESSION_STATUS_IDLE,
		}, nil),
	})
	defer c.Close()

	// Open session draft, then enable outbox persistence to test both failure and commit paths.
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid}
	c.Dispatch(&corev1.Event{NowMs: 2000, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftOpen{DraftOpen: &corev1.DraftOpenAction{Scope: scope, MachineId: "m-on"}},
	}}})
	c.m.attachments.persistOutbox = true
	// Attach a ready image item directly to the open draft so we exercise commitSessionSend.
	d := c.m.attachments.drafts[attachments.ScopeStorageKey(scope)]
	d.loadState = draftLoadLoaded
	d.items = append(d.items, &attItem{
		id:                "item-1",
		kind:              corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE,
		state:             corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY,
		uploadedMachineID: "m-on",
		remoteID:          "img-remote-1",
		expiresMs:         600_000,
	})

	c.Dispatch(&corev1.Event{NowMs: 2001, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "analyze screenshot"}},
	}}})
	c.Dispatch(&corev1.Event{NowMs: 2002, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{
		Event: &corev1.SessionEvent_SessionSetSwarm{SessionSetSwarm: &corev1.SessionSetSwarmAction{SessionId: sid, Enabled: true}},
	}}})

	viewComp := func() *corev1.SessionComposerView {
		t.Helper()
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sid}}})
		if err != nil {
			t.Fatalf("View(Session): %v", err)
		}
		return vm.GetSession().GetComposer()
	}

	// 1. Pre-send outbox write FAILS -> SwarmEnabled and draft text MUST be preserved for retry.
	sendEff := c.Dispatch(&corev1.Event{NowMs: 2003, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftSendSession{DraftSendSession: &corev1.DraftSendSessionAction{SessionId: sid, Mode: v1.SendMode_SEND_MODE_STEER}},
	}}})
	outWrites := findDraftWriteEffects(sendEff)
	if len(outWrites) != 1 {
		t.Fatalf("expected 1 outbox write effect, got %d", len(outWrites))
	}
	c.Dispatch(&corev1.Event{NowMs: 2004, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftStorageWriteResult{DraftStorageWriteResult: &corev1.DraftStorageWriteResultEvent{OpId: outWrites[0].OpId, Ok: false}},
	}}})
	if !viewComp().SwarmEnabled {
		t.Fatal("expected SwarmEnabled to remain true when outbox write fails")
	}
	if d.text != "analyze screenshot" {
		t.Fatalf("expected draft text preserved on outbox write failure, got %q", d.text)
	}

	// 2. Retry send and succeed outbox write -> SendRequest has "/swarm ", draft clears, SwarmEnabled resets.
	sendEff = c.Dispatch(&corev1.Event{NowMs: 2005, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftSendSession{DraftSendSession: &corev1.DraftSendSessionAction{SessionId: sid, Mode: v1.SendMode_SEND_MODE_STEER}},
	}}})
	outWrites = findDraftWriteEffects(sendEff)
	if len(outWrites) != 1 {
		t.Fatalf("expected 1 outbox write effect on retry, got %d", len(outWrites))
	}
	commitEff := c.Dispatch(&corev1.Event{NowMs: 2006, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{
		Event: &corev1.MediaEvent_DraftStorageWriteResult{DraftStorageWriteResult: &corev1.DraftStorageWriteResultEvent{OpId: outWrites[0].OpId, Ok: true}},
	}}})
	_, cmds := decodeDispatchedCommands(t, commitEff)
	var sent string
	for _, cmd := range cmds {
		if sr := cmd.GetSend(); sr != nil {
			sent = sr.GetText()
		}
	}
	if sent != "/swarm analyze screenshot" {
		t.Fatalf("sent text = %q, want %q", sent, "/swarm analyze screenshot")
	}
	if d.text != "" {
		t.Fatalf("expected draft text cleared after attachment+swarm send, got %q", d.text)
	}
	if viewComp().SwarmEnabled {
		t.Fatal("expected SwarmEnabled reset to false after attachment+swarm commit")
	}
}
