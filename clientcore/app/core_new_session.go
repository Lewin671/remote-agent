package app

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func (c *Core) maybeAutoPageNewSession(ctx *sync.StepContext, key string, psr lists.ProjectStartResult) {
	if key == "" {
		return
	}
	c.m.activeNewSessionPagingKey = key
	if !psr.Settled && c.m.state.World.HasMoreSessions {
		c.m.sync.RequestMoreSessions(ctx)
	}
}

func (c *Core) dispatchNewSessionUI(ctx *sync.StepContext, ev *corev1.NavigationEvent) []*corev1.Effect {
	var effects []*corev1.Effect
	st := c.m.state

	switch k := ev.GetEvent().(type) {
	case *corev1.NavigationEvent_NewSessionOpen:
		if k.NewSessionOpen != nil {
			c.clearProjectSearch(ctx)
			if k.NewSessionOpen.ProjectKey != "" {
				st.StandaloneProjectKey = k.NewSessionOpen.ProjectKey
			}
			key := c.m.activeNewSessionKey(k.NewSessionOpen.ProjectKey)
			if key != "" {
				d := c.m.ensureDraft(key)
				if d.ResetOnNextOpen && !d.Busy && !d.Frozen && d.Prompt == "" && d.AttachmentCount == 0 {
					d.ConfigChosen = false
					d.ModelChosen = false
					d.MachineChosen = false
					d.AgentOverride = v1.Agent_AGENT_UNSPECIFIED
					d.DisabledFromAgent = v1.Agent_AGENT_UNSPECIFIED
					d.ConfigInitialized = false
					d.ResetOnNextOpen = false
					d.DiskFull = false
					d.Swarm = false
				}
				psr := c.m.resolveDraftConfig(key, d)
				c.m.syncDraftAutoSupport(key, psr)
				if d.Config.MachineID != "" {
					c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
				}
				c.maybeAutoPageNewSession(ctx, key, psr)
			}
			ctx.Dirty.Add(false, false, true)
		}

	case *corev1.NavigationEvent_NewSessionClose:
		c.clearProjectSearch(ctx)
		if k.NewSessionClose != nil && k.NewSessionClose.ProjectKey != "" &&
			k.NewSessionClose.ProjectKey == c.m.activeNewSessionPagingKey {
			c.m.activeNewSessionPagingKey = ""
		}

	case *corev1.NavigationEvent_NewSessionSelectProject:
		if k.NewSessionSelectProject != nil && k.NewSessionSelectProject.ProjectKey != "" {
			c.clearProjectSearch(ctx)
			st.StandaloneProjectKey = k.NewSessionSelectProject.ProjectKey
			d := c.m.ensureDraft(st.StandaloneProjectKey)
			psr := c.m.resolveDraftConfig(st.StandaloneProjectKey, d)
			c.m.syncDraftAutoSupport(st.StandaloneProjectKey, psr)
			if d.Config.MachineID != "" {
				c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
			}
			c.maybeAutoPageNewSession(ctx, st.StandaloneProjectKey, psr)
			ctx.Dirty.Add(false, false, true)
		}

	case *corev1.NavigationEvent_NewSessionSelectMachine:
		if k.NewSessionSelectMachine != nil {
			key := c.m.activeNewSessionKey("")
			if d := c.m.ensureDraft(key); d != nil {
				mac := c.m.findMachine(k.NewSessionSelectMachine.MachineId)
				var agents []v1.Agent
				if mac != nil {
					agents = lists.MachineAgents(mac.Meta)
				}
				d.Config = lists.SwitchMachine(d.Config, k.NewSessionSelectMachine.MachineId, agents)
				d.Config.Agent = lists.EffectiveAgent(d.Config.Agent)
				d.ConfigInitialized = true
				d.ConfigChosen = true
				d.ModelChosen = false
				d.MachineChosen = true
				d.ResetOnNextOpen = false
				d.DiskFull = false
				d.DisabledFromAgent = v1.Agent_AGENT_UNSPECIFIED
				d.AgentOverride = d.Config.Agent
				if lists.EffectiveAgent(d.Config.Agent) != v1.Agent_AGENT_ANTIGRAVITY || !screens.MachineSupportsAgySwarm(c.m.findMachine(d.Config.MachineID)) {
					d.Swarm = false
				}
				c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
				op := buildFullSettingsOp(d.Config, true)
				c.m.sync.EnqueuePrefsOp(ctx, op, true, key)
				if c.m.attachments != nil {
					if ad := c.m.attachments.drafts["new:"+key]; ad != nil {
						if c.retargetDraftLocked(ctx, ad, d.Config.MachineID, &effects) {
							c.pumpAttachmentQueues(ctx, &effects)
						}
					}
				}
				ctx.Dirty.Add(false, false, true)
			}
		}

	case *corev1.NavigationEvent_NewSessionSelectAgent:
		if k.NewSessionSelectAgent != nil {
			key := c.m.activeNewSessionKey("")
			if d := c.m.ensureDraft(key); d != nil {
				d.AgentOverride = lists.EffectiveAgent(k.NewSessionSelectAgent.Agent)
				psr := lists.ResolveProjectStart(&st.World, key, d.Config.MachineID, d.AgentOverride, nil, false)
				d.Config = lists.SwitchAgent(psr.Config, &d.Config, d.AgentOverride)
				d.Config.Agent = lists.EffectiveAgent(d.Config.Agent)
				d.ConfigInitialized = true
				d.ConfigChosen = true
				d.ModelChosen = false
				d.ResetOnNextOpen = false
				d.DisabledFromAgent = v1.Agent_AGENT_UNSPECIFIED
				if lists.EffectiveAgent(d.Config.Agent) != v1.Agent_AGENT_ANTIGRAVITY || !screens.MachineSupportsAgySwarm(c.m.findMachine(d.Config.MachineID)) {
					d.Swarm = false
				}
				c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
				op := buildFullSettingsOp(d.Config, false)
				c.m.sync.EnqueuePrefsOp(ctx, op, true, key)
				c.maybeAutoPageNewSession(ctx, key, psr)
				ctx.Dirty.Add(false, false, true)
			}
		}

	case *corev1.NavigationEvent_NewSessionSelectModel:
		if k.NewSessionSelectModel != nil {
			key := c.m.activeNewSessionKey("")
			if d := c.m.ensureDraft(key); d != nil {
				act := k.NewSessionSelectModel
				d.Config.Agent = lists.EffectiveAgent(d.Config.Agent)
				orchModel, machineDefOrch := c.m.orchestratorModelFor(d.Config.MachineID, d.Config.Agent)
				applyStartConfigModelPatch(
					&d.Config,
					orchModel,
					machineDefOrch,
					act.Model,
					act.Effort,
					act.OrchestratorPlannerModel,
					act.OrchestratorPlannerEffort,
					act.OrchestratorExecutorModel,
					act.OrchestratorExecutorEffort,
				)
				if act.Model != nil && act.StandardContext == nil && c.m.standardContextFixed(d.Config) {
					d.Config.StandardContext = false
				}
				if act.StandardContext != nil {
					d.Config.StandardContext = !c.m.standardContextFixed(d.Config) && *act.StandardContext
				}
				if act.Mode != nil {
					d.Config.Mode = *act.Mode
				}
				if act.Model != nil || act.Effort != nil ||
					act.OrchestratorPlannerModel != nil || act.OrchestratorPlannerEffort != nil ||
					act.OrchestratorExecutorModel != nil || act.OrchestratorExecutorEffort != nil {
					d.ModelChosen = true
				}
				d.ConfigInitialized = true
				d.ConfigChosen = true
				d.ResetOnNextOpen = false
				op := buildFullSettingsOp(d.Config, false)
				c.m.sync.EnqueuePrefsOp(ctx, op, true, key)
				ctx.Dirty.Add(false, false, true)
			}
		}

	case *corev1.NavigationEvent_NewSessionRetryModels:
		key := ""
		if k.NewSessionRetryModels != nil {
			key = k.NewSessionRetryModels.ProjectKey
		}
		key = c.m.activeNewSessionKey(key)
		if d := c.m.ensureDraft(key); d != nil && d.Config.MachineID != "" {
			delete(st.MachineModels, screens.MachineAgentKey{
				MachineID: d.Config.MachineID,
				Agent:     lists.EffectiveAgent(d.Config.Agent),
			})
			delete(st.MachineSettings, d.Config.MachineID)
			c.m.stateDirty |= domMachineModels | domMachineSettings
			c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
		}

	case *corev1.NavigationEvent_NewSessionRetrySaveConfig:
		key := ""
		if k.NewSessionRetrySaveConfig != nil {
			key = k.NewSessionRetrySaveConfig.ProjectKey
		}
		key = c.m.activeNewSessionKey(key)
		if d := c.m.ensureDraft(key); d != nil && d.Config.Cwd != "" {
			op := buildFullSettingsOp(d.Config, false)
			c.m.sync.EnqueuePrefsOp(ctx, op, true, key)
			ctx.Dirty.Add(false, false, true)
		}

	case *corev1.NavigationEvent_NewSessionSubmit:
		if k.NewSessionSubmit != nil {
			key := c.m.activeNewSessionKey(k.NewSessionSubmit.ProjectKey)
			if d := c.m.ensureDraft(key); d != nil {
				if d.Busy {
					break
				}
				d.AutoModeSupported = k.NewSessionSubmit.AutoModeSupported
				if !d.ConfigInitialized {
					c.m.resolveDraftConfig(key, d)
				}
				cfg := screens.NewSessionSubmitConfig(d, key)
				var draftView *corev1.AttachmentDraftView
				if key != "" {
					draftView = st.AttachmentDraftView(&corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: key})
				}
				curSig := screens.BuildNewSessionStartSig(d.Prompt, cfg, draftView)
				if d.Frozen && d.SubmittedSig != "" && curSig != d.SubmittedSig {
					c.abandonNewSessionStart(ctx, key)
				}
				replayingFrozen := d.Frozen && c.m.sync.HasFrozenAttempt("create_session:"+key)
				var imgIDs, fileIDs []string
				if !replayingFrozen {
					var blocked bool
					imgIDs, fileIDs, blocked = c.prepareNewSessionAttachments(ctx, key, cfg.MachineID, "", &effects)
					if blocked {
						ctx.Dirty.Add(false, false, true)
						break
					}
				}
				promptToSend := d.Prompt
				if cfg.Swarm && lists.EffectiveAgent(cfg.Agent) == v1.Agent_AGENT_ANTIGRAVITY && screens.MachineSupportsAgySwarm(c.m.findMachine(cfg.MachineID)) {
					promptToSend = screens.FormatSwarmPrompt(promptToSend)
				}
				cmd := &v1.Command{
					Kind: &v1.Command_CreateSession{
						CreateSession: &v1.CreateSessionRequest{
							Cwd:             cfg.Cwd,
							Prompt:          promptToSend,
							Model:           cfg.Model,
							Effort:          cfg.Effort,
							Mode:            cfg.Mode,
							Agent:           lists.EffectiveAgent(cfg.Agent),
							ImageIds:        imgIDs,
							FileIds:         fileIDs,
							StandardContext: cfg.StandardContext,
							Orchestrator:    c.m.effectiveWireOrchestrator(cfg),
						},
					},
				}
				reqID, dispatched := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
					SlotKey:   "create_session:" + key,
					MachineID: cfg.MachineID,
					Command:   cmd,
				})
				if reqID != "" {
					c.m.pendingCmdMeta[reqID] = cmdMeta{
						kind:       cmdKindCreateSession,
						machineID:  cfg.MachineID,
						projectKey: key,
					}
					d.ActiveStartRequestID = reqID
				}
				if dispatched {
					if c.m.attachments != nil {
						if stStart := c.m.attachments.newSessionStarts[key]; stStart != nil {
							stStart.requestID = reqID
						}
					}
					d.Busy = true
					d.DiskFull = false
					d.StartError = ""
					d.StartErrorText = nil
					d.SubmittedSig = curSig
				} else if !replayingFrozen {
					c.releaseNewSessionStartProtection(key)
				}
				if !replayingFrozen {
					c.noteCreateSessionSubmitted(key, cmd.GetCreateSession())
				}
				ctx.Dirty.Add(true, true, true)
			}
		}

	case *corev1.NavigationEvent_NewSessionAbandonStart:
		key := ""
		if k.NewSessionAbandonStart != nil {
			key = k.NewSessionAbandonStart.ProjectKey
		}
		c.abandonNewSessionStart(ctx, c.m.activeNewSessionKey(key))

	case *corev1.NavigationEvent_NewSessionSetSwarm:
		if k.NewSessionSetSwarm != nil {
			key := c.m.activeNewSessionKey(k.NewSessionSetSwarm.ProjectKey)
			if d := c.m.ensureDraft(key); d != nil {
				if !d.ConfigInitialized {
					c.m.resolveDraftConfig(key, d)
				}
				supported := lists.EffectiveAgent(d.Config.Agent) == v1.Agent_AGENT_ANTIGRAVITY && screens.MachineSupportsAgySwarm(c.m.findMachine(d.Config.MachineID))
				next := k.NewSessionSetSwarm.Enabled && supported
				if d.Swarm != next {
					d.Swarm = next
					ctx.Dirty.Add(false, false, true)
				}
			}
		}
	}

	return effects
}

func (c *Core) abandonNewSessionStart(ctx *sync.StepContext, key string) {
	c.m.sync.AbandonAttempt(ctx, "create_session:"+key)
	c.releaseNewSessionStartProtection(key)
	if d := c.m.state.NewSessions[key]; d != nil {
		if d.ActiveStartRequestID != "" {
			delete(c.m.pendingCmdMeta, d.ActiveStartRequestID)
		}
		d.Busy = false
		d.Frozen = false
		d.Expired = false
		d.UnknownStart = false
		d.DiskFull = false
		d.StartError = ""
		d.StartErrorText = nil
		d.ActiveStartRequestID = ""
		d.SubmittedSig = ""
	}
	ctx.Dirty.Add(false, false, true)
}
