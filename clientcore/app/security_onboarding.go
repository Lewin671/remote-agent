package app

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// ---- Onboarding Handlers ----

func (c *Core) cancelJoinIfActive(ctx *sync.StepContext) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.JoinRegistering || ui.JoinPendingRegistration {
		return
	}
	if ui.JoinPairingID != "" || ui.JoinBusy {
		pid := ui.JoinPairingID
		ui.JoinPairingID = ""
		ui.JoinBusy = false
		sc.joinModalGen++
		c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowCancelJoinPairing, PairingID: pid}, nil)
	}
}

func (c *Core) handleOnboardingSetMode(ctx *sync.StepContext, act *corev1.OnboardingSetModeAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.Mode == corev1.OnboardingMode_ONBOARDING_MODE_JOIN && act.Mode != corev1.OnboardingMode_ONBOARDING_MODE_JOIN {
		c.cancelJoinIfActive(ctx)
	}
	if ui.Mode == corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY && act.Mode != corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY {
		c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StopManagedPoll(security.PollRecoveryWindow))
	}

	mode := act.Mode
	if mode == corev1.OnboardingMode_ONBOARDING_MODE_UNSPECIFIED {
		mode = corev1.OnboardingMode_ONBOARDING_MODE_ENTRY
	}
	ui.Mode = mode
	if act.ExistingRepair {
		ui.JoinExistingRepair = true
		if act.ExistingServer != "" {
			ui.JoinExistingServer, ui.JoinServerInput = act.ExistingServer, act.ExistingServer
		}
	}
	switch mode {
	case corev1.OnboardingMode_ONBOARDING_MODE_JOIN:
		ui.JoinBanner = clearBanner
		if ui.JoinServerInput == "" {
			ui.JoinServerInput = ui.EntryDefaultServer
		}
		if p := parsePairLinkStruct(act.InitialUrl); p != nil {
			applyParsedPairLink(ui, p)
			c.startJoinPairing(ctx)
		}
	case corev1.OnboardingMode_ONBOARDING_MODE_CREATE:
		ui.CreateBanner = clearBanner
		if ui.CreateServerInput == "" {
			ui.CreateServerInput = ui.EntryDefaultServer
		}
	case corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY:
		ui.RecBanner = clearBanner
		if ui.RecServerInput == "" {
			ui.RecServerInput = ui.EntryDefaultServer
		}
	}
	sc.dirty.Onboarding = true
	return nil
}

func (c *Core) handleOnboardingCreateEdit(act *corev1.OnboardingCreateEditAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	if act.HasServerInput {
		sc.ui.CreateServerInput = act.ServerInput
	}
	if act.HasCodeSavedChecked {
		sc.ui.CreateCodeSaved = act.CodeSavedChecked
	}
	sc.dirty.Onboarding = true
	return nil
}

func isPublishedUnsavedOp(p *corev1.SecurityPendingOpSummary) bool {
	return p != nil && security.SummaryOpPhase(p) == security.PendingOpPhasePublished && !p.CodeSaved
}

func (c *Core) prepareCreationOp(ctx *sync.StepContext, server string, persisted bool) {
	ui := &c.m.ensureSec().ui
	c.runCreateOp(ctx, security.WorkflowRequest{Kind: security.WorkflowPrepareCreation, Server: server, StoragePersisted: persisted},
		func(_ *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect {
			if res.RecoveryCode != "" {
				ui.CreateRecoveryCode, ui.CreateCodeSaved, ui.CreateTokenAgain = res.RecoveryCode, false, false
			} else if res.ResumedDraft {
				ui.CreateMissingCodeAck = res.Status != nil && isPublishedUnsavedOp(res.Status.PendingOp)
			}
			return nil
		})
}

func (c *Core) continueCreationOp(ctx *sync.StepContext, req security.WorkflowRequest) {
	ui := &c.m.ensureSec().ui
	c.runCreateOp(ctx, req, func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect {
		if isAdoptedReady(res) {
			return c.enterReadyAccount(ctx, res.Status, res.AccountAdopted)
		}
		if res.Status != nil && isPublishedUnsavedOp(res.Status.PendingOp) {
			ui.CreateMissingCodeAck = true
		}
		return nil
	})
}

func (c *Core) handleOnboardingCreateSubmit(ctx *sync.StepContext, act *corev1.OnboardingCreateSubmitAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.CreateBusy {
		return nil
	}
	// Asked again after a failure, the setup token stays on the page while that attempt runs.
	ui.CreateTokenAgain = ui.CreateTokenAgain || ui.CreateBanner.Visible
	ui.CreateBanner = clearBanner
	if act.ServerInput != "" {
		ui.CreateServerInput = strings.TrimSpace(act.ServerInput)
	}
	var pendingOp *corev1.SecurityPendingOpSummary
	if ui.Status != nil {
		pendingOp = ui.Status.PendingOp
	}
	hasPendingCreate := security.SummaryOpKind(pendingOp) == security.PendingOpKindCreate

	if ui.CreateMissingCodeAck || (hasPendingCreate && isPublishedUnsavedOp(pendingOp) && ui.CreateRecoveryCode == "") {
		c.continueCreationOp(ctx, security.WorkflowRequest{Kind: security.WorkflowAdoptCreationWithoutCode})
		return nil
	}

	if ui.CreateRecoveryCode != "" || act.ConfirmCodeSaved {
		if !ui.CreateCodeSaved && !act.ConfirmCodeSaved {
			ui.CreateBanner, sc.dirty.Onboarding = warnBanner(text.Msg(text.KeySecurityConfirmRecoveryCodeSavedFirst)), true
			return nil
		}
		ui.CreateCodeSaved = true
		setupToken := act.SetupToken
		c.runCreateOp(ctx, security.WorkflowRequest{Kind: security.WorkflowConfirmCreationCodeSaved},
			func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect {
				if isAdoptedReady(res) {
					return c.enterReadyAccount(ctx, res.Status, res.AccountAdopted)
				}
				c.continueCreationOp(ctx, security.WorkflowRequest{Kind: security.WorkflowContinueCreation, SetupToken: setupToken})
				return nil
			})
		return nil
	}

	if hasPendingCreate {
		c.continueCreationOp(ctx, security.WorkflowRequest{Kind: security.WorkflowContinueCreation, SetupToken: act.SetupToken})
		return nil
	}

	server := strings.TrimSpace(ui.CreateServerInput)
	if server == "" {
		return nil
	}
	if c.clientCfg != nil && c.clientCfg.requestStoragePersist {
		ui.CreateBusy, sc.dirty.Onboarding = true, true
		_, effs := c.requestPersistEffect(secPersistCreate, server, "")
		return effs
	}
	c.prepareCreationOp(ctx, server, true)
	return nil
}

func updateJoinCode(ui *screens.SecurityUIState, raw string) {
	if digits := screens.NormalizePairingCodeDigits(raw); digits != ui.JoinCodeDigits {
		ui.JoinCommitHint, ui.JoinRawLink, ui.JoinCodeDigits = nil, "", digits
	}
}

func updateJoinServer(ui *screens.SecurityUIState, srv string) {
	if !ui.JoinExistingRepair && srv != ui.JoinServerInput {
		ui.JoinCommitHint, ui.JoinRawLink, ui.JoinServerInput = nil, "", srv
	}
}

func (c *Core) handleOnboardingJoinEdit(act *corev1.OnboardingJoinEditAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	if act.HasCodeInput {
		updateJoinCode(&sc.ui, act.CodeInput)
	}
	if act.HasServerInput {
		updateJoinServer(&sc.ui, act.ServerInput)
	}
	sc.dirty.Onboarding = true
	return nil
}

func (c *Core) handleOnboardingJoinSubmit(ctx *sync.StepContext, act *corev1.OnboardingJoinSubmitAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.JoinBusy {
		return nil
	}
	if ui.JoinPendingRegistration {
		if strings.TrimSpace(act.RawLink) != "" || strings.TrimSpace(act.CodeInput) != "" || strings.TrimSpace(act.ServerInput) != "" {
			ui.JoinBanner, sc.dirty.Onboarding = errBanner(text.Msg(text.KeySecurityFinishTheCurrentSecurityOperationFirst)), true
			return nil
		}
		ui.JoinBanner, sc.dirty.Onboarding = clearBanner, true
		c.resumePendingRegistration(ctx)
		return nil
	}
	if act.RawLink != "" {
		p := parsePairLinkStruct(act.RawLink)
		if p == nil {
			ui.JoinBanner = errBannerAct(text.Msg(text.KeySecurityAndroidThisIsNotARemoteAgentPairingQrCode), corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_REFILL)
			sc.dirty.Onboarding = true
			return nil
		}
		applyParsedPairLink(ui, p)
	} else {
		if act.CodeInput != "" {
			updateJoinCode(ui, act.CodeInput)
		}
		if act.ServerInput != "" {
			updateJoinServer(ui, strings.TrimSpace(act.ServerInput))
		}
	}
	c.startJoinPairing(ctx)
	return nil
}

func (c *Core) startJoinPairing(ctx *sync.StepContext) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	digits := screens.NormalizePairingCodeDigits(ui.JoinCodeDigits)
	server := strings.TrimSpace(ui.JoinServerInput)
	if ui.JoinExistingRepair && ui.JoinExistingServer != "" {
		server = ui.JoinExistingServer
	}
	if len(digits) != 8 || server == "" {
		return
	}
	sc.joinModalGen++
	gen := sc.joinModalGen
	ui.JoinBusy, ui.JoinStep, ui.JoinBanner, ui.JoinSASEmoji = true, corev1.JoinPairingStep_JOIN_PAIRING_STEP_WORKING, clearBanner, nil
	var platform, desc string
	if c.clientCfg != nil {
		platform, desc = c.clientCfg.platform, c.clientCfg.deviceDescription
	}
	c.runSecOp(ctx, security.WorkflowRequest{
		Kind:           security.WorkflowStartJoinPairing,
		Server:         server,
		Code:           digits,
		CommitHint:     ui.JoinCommitHint,
		ExistingRepair: ui.JoinExistingRepair,
		ExistingServer: ui.JoinExistingServer,
		RawLink:        ui.JoinRawLink,
		Platform:       platform,
		Description:    desc,
	}, func(cbCtx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
		if gen != sc.joinModalGen {
			if res.Ok && res.Pairing != nil && res.Pairing.PairingId != "" {
				c.runSecOp(cbCtx, security.WorkflowRequest{Kind: security.WorkflowCancelJoinPairing, PairingID: res.Pairing.PairingId}, nil)
			}
			return nil
		}
		ui.JoinBusy, sc.dirty.Onboarding = false, true
		if !res.Ok {
			if res.Status != nil && res.Status.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_REGISTRATION {
				ui.JoinPendingRegistration, ui.JoinStep = true, corev1.JoinPairingStep_JOIN_PAIRING_STEP_WORKING
			} else {
				ui.JoinStep = corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM
			}
			ui.JoinBanner = c.joinErrorBanner(res, errTxt)
			return nil
		}
		if res.Pairing != nil {
			ui.JoinPairingID = res.Pairing.PairingId
			ui.JoinSASEmoji = append([]string(nil), res.Pairing.SasEmoji...)
			ui.JoinRegistering = res.Pairing.Registering
			ui.JoinStep = corev1.JoinPairingStep_JOIN_PAIRING_STEP_COMPARE_SAS
		}
		return nil
	})
	sc.dirty.Onboarding = true
}

func (c *Core) confirmJoinSASOp(ctx *sync.StepContext) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	gen := sc.joinModalGen
	ui.JoinBusy, ui.JoinStep, ui.JoinBanner = true, corev1.JoinPairingStep_JOIN_PAIRING_STEP_WAITING_APPROVAL, clearBanner
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowConfirmJoinSAS, PairingID: ui.JoinPairingID},
		func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			if res.Ok && isAdoptedReady(res) {
				ui.JoinBusy, sc.dirty.Onboarding = false, true
				return c.enterReadyAccount(ctx, res.Status, res.AccountAdopted)
			}
			if gen != sc.joinModalGen {
				return nil
			}
			ui.JoinBusy, sc.dirty.Onboarding = false, true
			if !res.Ok {
				if res.Status != nil && res.Status.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_REGISTRATION {
					ui.JoinPendingRegistration, ui.JoinRegistering, ui.JoinStep = true, true, corev1.JoinPairingStep_JOIN_PAIRING_STEP_WORKING
				}
				ui.JoinBanner = c.joinErrorBanner(res, errTxt)
				return nil
			}
			return nil
		})
}

func (c *Core) handleOnboardingJoinConfirmSAS(ctx *sync.StepContext) []*corev1.Effect {
	sc := c.m.ensureSec()
	if sc.ui.JoinBusy || sc.ui.JoinPairingID == "" {
		return nil
	}
	c.confirmJoinSASOp(ctx)
	sc.dirty.Onboarding = true
	return nil
}

func (c *Core) handleOnboardingJoinCancel(ctx *sync.StepContext) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.JoinRegistering || ui.JoinPendingRegistration {
		return nil
	}
	sc.joinModalGen++
	pid := ui.JoinPairingID
	ui.JoinPairingID, ui.JoinSASEmoji, ui.JoinBusy = "", nil, false
	ui.JoinStep = corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM
	ui.JoinBanner = infoBanner(text.Msg(text.KeySecurityStoppedWaitingRejectTheOldRequestOnTheManaging))
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowCancelJoinPairing, PairingID: pid}, nil)
	sc.dirty.Onboarding = true
	return nil
}

func (c *Core) handleOnboardingJoinBannerAction(ctx *sync.StepContext) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	act := ui.JoinBanner.Action
	ui.JoinBanner = clearBanner
	switch act {
	case corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY:
		if ui.JoinPendingRegistration {
			c.resumePendingRegistration(ctx)
		} else if ui.JoinPairingID != "" && ui.JoinStep == corev1.JoinPairingStep_JOIN_PAIRING_STEP_WAITING_APPROVAL {
			c.confirmJoinSASOp(ctx)
		} else {
			c.startJoinPairing(ctx)
		}
	case corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_REFILL,
		corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RESTART:
		sc.joinModalGen++
		c.cancelJoinIfActive(ctx)
		ui.JoinStep, ui.JoinSASEmoji, ui.JoinCommitHint, ui.JoinRawLink = corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM, nil, nil, ""
		if act == corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RESTART {
			ui.JoinCodeDigits = ""
		}
	}
	sc.dirty.Onboarding = true
	return nil
}

func (c *Core) handleOnboardingRecoveryEdit(act *corev1.OnboardingRecoveryEditAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	if act.HasServerInput {
		sc.ui.RecServerInput = act.ServerInput
	}
	if act.HasCodeSavedChecked {
		sc.ui.RecCodeSaved = act.CodeSavedChecked
	}
	sc.dirty.Onboarding = true
	return nil
}

func (c *Core) prepareRecoveryOp(ctx *sync.StepContext, server, oldCode string) {
	ui := &c.m.ensureSec().ui
	c.runRecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowPrepareEmergencyRecovery, Server: server, Code: oldCode},
		func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect {
			if res.RecoveryCode != "" {
				ui.RecNewCode, ui.RecCodeSaved = res.RecoveryCode, false
			}
			c.syncRecoveryPhase(ctx, res)
			return nil
		})
}

func (c *Core) handleOnboardingRecoveryAction(ctx *sync.StepContext, act *corev1.OnboardingRecoveryAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.RecBusy {
		return nil
	}
	if act.ServerInput != "" {
		ui.RecServerInput = strings.TrimSpace(act.ServerInput)
	}

	switch act.Kind {
	case corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_PREPARE:
		server := strings.TrimSpace(ui.RecServerInput)
		if server == "" || strings.TrimSpace(act.OldCode) == "" {
			return nil
		}
		if c.clientCfg != nil && c.clientCfg.requestStoragePersist {
			ui.RecBusy, ui.RecBanner, sc.dirty.Onboarding = true, clearBanner, true
			_, effs := c.requestPersistEffect(secPersistRecovery, server, act.OldCode)
			return effs
		}
		c.prepareRecoveryOp(ctx, server, act.OldCode)
	case corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_CONTINUE_SIGNING:
		c.runRecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowContinueRecoverySigning, Code: act.OldCode},
			func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect {
				c.syncRecoveryPhase(ctx, res)
				return nil
			})
	case corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT,
		corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE:
		needsConfirm := screens.RecoveryNeedsCodeConfirm(ui)
		if needsConfirm && !ui.RecCodeSaved {
			return nil
		}
		runNext := func(cbCtx *sync.StepContext) {
			if act.Kind == corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE {
				c.runRecOp(cbCtx, security.WorkflowRequest{Kind: security.WorkflowCompleteRecovery},
					func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect {
						c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StopManagedPoll(security.PollRecoveryWindow))
						return c.enterReadyAccount(ctx, res.Status, res.AccountAdopted)
					})
			} else {
				c.runRecOp(cbCtx, security.WorkflowRequest{Kind: security.WorkflowResumeRecovery},
					func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect {
						c.syncRecoveryPhase(ctx, res)
						return nil
					})
			}
		}
		if needsConfirm {
			c.runRecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowConfirmRecoveryCodeSaved},
				func(cbCtx *sync.StepContext, _ *security.WorkflowResult) []*corev1.Effect {
					ui.RecCodeSaved = true
					runNext(cbCtx)
					return nil
				})
		} else {
			runNext(ctx)
		}
	case corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_DISCARD_UNSIGNED,
		corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_DISCARD_REJECTED:
		kind := security.WorkflowDiscardRejectedRecovery
		if act.Kind == corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_DISCARD_UNSIGNED {
			kind = security.WorkflowDiscardUnsignedRecovery
		}
		c.runRecOp(ctx, security.WorkflowRequest{Kind: kind}, func(ctx *sync.StepContext, _ *security.WorkflowResult) []*corev1.Effect {
			c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StopManagedPoll(security.PollRecoveryWindow))
			ui.RecPhase, ui.RecNewCode, ui.RecCodeSaved, ui.RecReadyMs, ui.RecBanner = corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_FORM, "", false, 0, clearBanner
			return nil
		})
	}
	return nil
}
