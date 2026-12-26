package app

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// ---- AddDevice (Initiator Pairing) Handlers ----

func (c *Core) resetAddDeviceSession() {
	sc := c.m.ensureSec()
	sc.addModalGen++
	ui := &sc.ui
	ui.AddStep, ui.AddPairingID, ui.AddRawCode, ui.AddQRURL, ui.AddExpiresMs = corev1.AddDeviceStep_ADD_DEVICE_STEP_IDLE, "", "", "", 0
	ui.AddSASEmoji, ui.AddJoinerKind, ui.AddSASConfirmed, ui.AddUserToggledCandidates = nil, v1.DeviceKind_DEVICE_KIND_UNSPECIFIED, false, false
	ui.AddReplaceOldLabel, ui.AddReplaceOldHint, ui.AddCandidates, ui.AddRemoveOldWarning = nil, nil, nil, nil
	ui.AddSelectedRemoveIDs, ui.AddBusy, ui.AddBanner = make(map[string]bool), false, clearBanner
}

func (c *Core) cancelActiveAddPairing(ctx *sync.StepContext, pid string) {
	if pid == "" {
		return
	}
	c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StopManagedPoll(security.PollNone))
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowCancelPairing, PairingID: pid}, nil)
}

func (c *Core) handleAddDeviceOpen(ctx *sync.StepContext, act *corev1.AddDeviceOpenAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	replacesChanged := act.ReplacesDeviceId != ui.AddReplacesDeviceID
	ui.AddOpen = true
	ui.AddReplacesDeviceID = act.ReplacesDeviceId
	ui.AddReplacesMachineName = c.m.sync.MachineDisplayName(act.ReplacesDeviceId)
	if act.WebOrigin != "" {
		ui.AddWebOrigin = act.WebOrigin
	}
	delivering := ui.Status != nil && ui.Status.PendingOp != nil && ui.Status.PendingOp.HasDelivery
	if replacesChanged || ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_DONE || ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_FAILED ||
		// Since the page was left, the device got in, or its unfinished pairing was removed.
		ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_DELIVERING && !ui.AddBusy && !delivering {
		if ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_WAITING_JOINER || ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS {
			c.cancelActiveAddPairing(ctx, ui.AddPairingID)
		}
		c.resetAddDeviceSession()
	}
	if delivering {
		ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_DELIVERING
		ui.AddPairingID = ui.Status.PendingOp.DeliveryPairingId
		c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StartInitiatorDeliveryPoll(c.m.sync.NowMs(), ui.AddPairingID))
		sc.dirty.AddDevice = true
		return nil
	}
	if act.AutoStart && ui.Status != nil && ui.Status.IsAuthority && ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_IDLE {
		c.startAddDevicePairing(ctx)
	}
	sc.dirty.AddDevice = true
	return nil
}

func (c *Core) handleAddDeviceClose(ctx *sync.StepContext, act *corev1.AddDeviceCloseAction) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if act != nil && act.ReplacesDeviceId != "" && act.ReplacesDeviceId != ui.AddReplacesDeviceID {
		return nil
	}
	ui.AddOpen = false
	if ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_WAITING_JOINER || ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS {
		c.cancelActiveAddPairing(ctx, ui.AddPairingID)
		c.resetAddDeviceSession()
	} else if ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_GENERATING ||
		ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_DONE ||
		ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_FAILED {
		c.resetAddDeviceSession()
	}
	sc.dirty.AddDevice = true
	return nil
}

func (c *Core) startAddDevicePairing(ctx *sync.StepContext) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.AddBusy {
		return
	}
	c.resetAddDeviceSession()
	gen := sc.addModalGen
	ui.AddStep, ui.AddBusy, sc.dirty.AddDevice = corev1.AddDeviceStep_ADD_DEVICE_STEP_GENERATING, true, true
	c.runSecOp(ctx, security.WorkflowRequest{
		Kind:             security.WorkflowStartPairing,
		WebOrigin:        ui.AddWebOrigin,
		ReplacesDeviceID: ui.AddReplacesDeviceID,
	}, func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
		if gen != sc.addModalGen {
			if res.Ok && res.Pairing != nil && res.Pairing.PairingId != "" {
				c.cancelActiveAddPairing(ctx, res.Pairing.PairingId)
			}
			return nil
		}
		ui.AddBusy, sc.dirty.AddDevice = false, true
		if !res.Ok {
			ui.AddStep, ui.AddBanner = corev1.AddDeviceStep_ADD_DEVICE_STEP_FAILED, errBannerAct(errTxt, corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY)
			return nil
		}
		if res.Pairing != nil {
			c.applyInitiatorPairingInfo(res.Pairing)
			ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_WAITING_JOINER
			c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StartInitiatorJoinedPoll(c.m.sync.NowMs(), res.Pairing.PairingId))
		}
		return nil
	})
}

func (c *Core) isExitOrDeleteInProgress() bool {
	if c.m.sync.IsExitingAccount() {
		return true
	}
	if sc := c.m.sec; sc != nil {
		ui := &sc.ui
		if ui.DeleteAccountBusy ||
			ui.Exit.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING ||
			ui.Exit.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING {
			return true
		}
	}
	return false
}

func (c *Core) handleAddDeviceAction(ctx *sync.StepContext, act *corev1.AddDeviceAction) []*corev1.Effect {
	if act == nil || c.isExitOrDeleteInProgress() {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	switch act.Kind {
	case corev1.AddDeviceActionKind_ADD_DEVICE_ACTION_KIND_GENERATE:
		c.startAddDevicePairing(ctx)
	case corev1.AddDeviceActionKind_ADD_DEVICE_ACTION_KIND_SET_SAS_CONFIRMED:
		if ui.AddStep != corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS {
			return nil
		}
		ui.AddSASConfirmed = act.Flag
	case corev1.AddDeviceActionKind_ADD_DEVICE_ACTION_KIND_TOGGLE_REMOVE_CANDIDATE:
		if act.DeviceId != "" {
			if ui.AddSelectedRemoveIDs == nil {
				ui.AddSelectedRemoveIDs = make(map[string]bool)
			}
			ui.AddUserToggledCandidates = true
			ui.AddSelectedRemoveIDs[act.DeviceId] = act.Flag
		}
	case corev1.AddDeviceActionKind_ADD_DEVICE_ACTION_KIND_APPROVE:
		if ui.AddBusy || ui.AddPairingID == "" || !ui.AddSASConfirmed || ui.AddStep != corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS {
			return nil
		}
		c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StopManagedPoll(security.PollNone))
		var removeIDs []string
		for _, cand := range ui.AddCandidates {
			if cand != nil && ui.AddSelectedRemoveIDs[cand.DeviceId] {
				removeIDs = append(removeIDs, cand.DeviceId)
			}
		}
		gen := sc.addModalGen
		ui.AddStep, ui.AddBusy, ui.AddBanner = corev1.AddDeviceStep_ADD_DEVICE_STEP_APPROVING, true, clearBanner
		c.runSecOp(ctx, security.WorkflowRequest{
			Kind:            security.WorkflowApprovePairing,
			PairingID:       ui.AddPairingID,
			SASConfirmed:    true,
			RemoveDeviceIDs: removeIDs,
		}, func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			if gen != sc.addModalGen {
				if res.Ok && res.Pairing != nil && res.Pairing.Delivered {
					c.m.sync.RefreshDevices(ctx, true)
				}
				return nil
			}
			ui.AddBusy, sc.dirty.AddDevice = false, true
			if !res.Ok {
				ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS
				if res.Uncertain {
					ui.AddBanner = warnBanner(errTxt)
				} else {
					ui.AddBanner = errBanner(errTxt)
				}
				return nil
			}
			if res.Pairing != nil {
				c.applyInitiatorPairingInfo(res.Pairing)
				if res.Pairing.Delivered {
					ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_DONE
					c.m.sync.RefreshDevices(ctx, true)
				} else {
					ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_DELIVERING
					c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StartInitiatorDeliveryPoll(c.m.sync.NowMs(), res.Pairing.PairingId))
				}
			}
			return nil
		})
	case corev1.AddDeviceActionKind_ADD_DEVICE_ACTION_KIND_CANCEL:
		c.cancelActiveAddPairing(ctx, ui.AddPairingID)
		c.resetAddDeviceSession()
	case corev1.AddDeviceActionKind_ADD_DEVICE_ACTION_KIND_RETRY:
		if ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_DELIVERING && ui.AddPairingID != "" {
			pid := ui.AddPairingID
			gen := sc.addModalGen
			ui.AddBusy, ui.AddBanner = true, clearBanner
			c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowFinishPairingDelivery, PairingID: pid},
				func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
					if gen != sc.addModalGen {
						if res.Ok && res.Pairing != nil && res.Pairing.Delivered {
							c.m.sync.RefreshDevices(ctx, true)
						}
						return nil
					}
					ui.AddBusy, sc.dirty.AddDevice = false, true
					if !res.Ok {
						ui.AddBanner = deliveryBanner(errTxt, res.Meta)
						return nil
					}
					if res.Pairing != nil && res.Pairing.Delivered {
						c.applyInitiatorPairingInfo(res.Pairing)
						ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_DONE
						c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StopManagedPoll(security.PollInitiatorDelivery))
						c.m.sync.RefreshDevices(ctx, true)
					} else {
						c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StartInitiatorDeliveryPoll(c.m.sync.NowMs(), pid))
					}
					return nil
				})
		} else {
			c.startAddDevicePairing(ctx)
		}
	}
	sc.dirty.AddDevice = true
	return nil
}

// ---- AccountSecurity Handlers ----

func (c *Core) clearRotationCodeInMemory() {
	ui := &c.m.ensureSec().ui
	ui.SecRotationCode, ui.SecRotationCodeSaved = "", false
}

func hasBlockingStateOrLeaseOp(st *corev1.SecurityWorkflowStatus) bool {
	if st == nil {
		return false
	}
	k := security.SummaryOpKind(st.PendingOp)
	return k == security.PendingOpKindState || k == security.PendingOpKindLease
}

func (c *Core) handleAccountSecurityOpen(ctx *sync.StepContext, act *corev1.AccountSecurityOpenAction) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if act != nil && act.Subpage != corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_UNSPECIFIED {
		ui.SecSubpage = act.Subpage
	} else {
		ui.SecSubpage = corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW
	}
	ui.SecSuccessNotice, ui.SecErrorBanner = nil, clearBanner
	if ui.Initialized || ui.Status != nil {
		c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowSyncNow},
			func(_ *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
				sc.dirty.AccountSecurity = true
				// Nobody asked for this read. Without a connection the page already says its state may be out of date.
				if !res.Ok && !res.Uncertain && sc.secWriteOpID == 0 {
					ui.SecErrorBanner = errBanner(errTxt)
				}
				return nil
			})
	}
	c.m.sync.RefreshDevices(ctx, false)
	sc.dirty.AccountSecurity = true
	return nil
}

func (c *Core) handleAccountSecurityClose() []*corev1.Effect {
	sc := c.m.ensureSec()
	c.clearRotationCodeInMemory()
	sc.ui.SecSubpage = corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW
	sc.dirty.AccountSecurity = true
	return nil
}

func (c *Core) handleAccountSecurityAction(ctx *sync.StepContext, act *corev1.AccountSecurityAction) []*corev1.Effect {
	if act == nil || c.isExitOrDeleteInProgress() {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	switch act.Kind {
	case corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE:
		if act.Subpage != corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_UNSPECIFIED {
			if ui.SecSubpage == corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY &&
				act.Subpage != corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY {
				c.clearRotationCodeInMemory()
			}
			ui.SecSubpage = act.Subpage
		}
		if act.Subpage != corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW {
			ui.SecSuccessNotice = nil
		}
		ui.SecErrorBanner = clearBanner

	case corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_REFRESH:
		c.runAccountOp(ctx, security.WorkflowRequest{Kind: security.WorkflowSyncNow}, false, nil)
		c.m.sync.RefreshDevices(ctx, true)
	case corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_RENEW_LEASE:
		if ui.SecBusy {
			return nil
		}
		if hasBlockingStateOrLeaseOp(ui.Status) {
			ui.SecErrorBanner, sc.dirty.AccountSecurity = errBanner(text.Msg(text.KeySecurityFinishTheCurrentSecurityOperationBeforeRenewing)), true
			return nil
		}
		c.runAccountOp(ctx, security.WorkflowRequest{Kind: security.WorkflowRenewLease, Force: true}, true,
			func(_ *sync.StepContext, res *security.WorkflowResult) {
				if hasBlockingStateOrLeaseOp(res.Status) {
					ui.SecErrorBanner = errBanner(text.Msg(text.KeySecurityFinishTheCurrentSecurityOperationBeforeRenewing))
					return
				}
				ui.SecSuccessNotice = text.Msg(text.KeySecurityRemoteControlRenewed)
			})
	case corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_CONTINUE_PENDING,
		corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_RETRY_PENDING_REMOVE:
		if ui.SecBusy {
			return nil
		}
		c.runAccountOp(ctx, security.WorkflowRequest{Kind: security.WorkflowResumePendingOp}, true,
			func(ctx *sync.StepContext, _ *security.WorkflowResult) {
				c.m.sync.RefreshDevices(ctx, true)
				if (ui.Status == nil || ui.Status.PendingOp == nil) && ui.SecSubpage == corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_PENDING_OP {
					ui.SecSubpage = corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW
				}
			})
	case corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_DISCARD_PENDING:
		if ui.SecBusy {
			return nil
		}
		abandonHandoff := act.Flag || (ui.Status != nil && security.SummaryOpKind(ui.Status.PendingOp) == security.PendingOpKindOffer)
		c.runAccountOp(ctx, security.WorkflowRequest{Kind: security.WorkflowDiscardPendingOp, AckPublished: abandonHandoff}, true,
			func(*sync.StepContext, *security.WorkflowResult) {
				c.clearRotationCodeInMemory()
				ui.HandoffPreparedCode, ui.HandoffCodeSaved, sc.dirty.Handoff = "", false, true
				if ui.SecSubpage == corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_PENDING_OP {
					ui.SecSubpage = corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW
				}
			})
	case corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_PREPARE_ROTATION:
		if ui.SecBusy {
			return nil
		}
		c.runAccountOp(ctx, security.WorkflowRequest{Kind: security.WorkflowPrepareRecoveryRotation}, true,
			func(_ *sync.StepContext, res *security.WorkflowResult) {
				ui.SecRotationCode, ui.SecRotationCodeSaved = res.RecoveryCode, false
			})
	case corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_ROTATION_SAVED:
		ui.SecRotationCodeSaved = act.Flag
	case corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_PUBLISH_ROTATION:
		if ui.SecBusy || !ui.SecRotationCodeSaved {
			return nil
		}
		c.runAccountOp(ctx, security.WorkflowRequest{Kind: security.WorkflowConfirmRecoveryRotation}, true,
			func(*sync.StepContext, *security.WorkflowResult) {
				c.clearRotationCodeInMemory()
				ui.SecSuccessNotice = text.Msg(text.KeySecurityRecoveryCodeUpdatedThePreviousCodeAndPendingRecovery)
			})
	}
	sc.dirty.AccountSecurity = true
	return nil
}

// ---- Handoff Handlers ----

func (c *Core) prepareHandoffCodeOp(ctx *sync.StepContext, persisted bool) {
	ui := &c.m.ensureSec().ui
	c.runHandoffOp(ctx, security.WorkflowRequest{Kind: security.WorkflowPrepareHandoffCode, StoragePersisted: persisted}, true,
		func(_ *sync.StepContext, res *security.WorkflowResult) {
			ui.HandoffPreparedCode, ui.HandoffCodeSaved = res.RecoveryCode, false
		})
}

func (c *Core) handleHandoffAction(ctx *sync.StepContext, act *corev1.HandoffAction) []*corev1.Effect {
	if act == nil || c.isExitOrDeleteInProgress() {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	switch act.Kind {
	case corev1.HandoffActionKind_HANDOFF_ACTION_KIND_OPEN,
		corev1.HandoffActionKind_HANDOFF_ACTION_KIND_REFRESH_CANDIDATES:
		if sc.handoffWriteOpID == 0 {
			ui.HandoffMessageBanner, ui.HandoffErrorBanner = nil, clearBanner
		}
		if ui.Status != nil && ui.Status.IsAuthority {
			c.runHandoffOp(ctx, security.WorkflowRequest{Kind: security.WorkflowListHandoffCandidates}, false,
				func(_ *sync.StepContext, res *security.WorkflowResult) {
					ui.HandoffCandidates = res.HandoffCandidates
				})
			c.m.sync.RefreshDevices(ctx, act.Kind == corev1.HandoffActionKind_HANDOFF_ACTION_KIND_REFRESH_CANDIDATES)
		}
	case corev1.HandoffActionKind_HANDOFF_ACTION_KIND_REQUEST_TRANSFER:
		ui.HandoffConfirmTargetID, ui.HandoffErrorBanner = act.TargetDeviceId, clearBanner
	case corev1.HandoffActionKind_HANDOFF_ACTION_KIND_CANCEL_TRANSFER:
		ui.HandoffConfirmTargetID = ""
	case corev1.HandoffActionKind_HANDOFF_ACTION_KIND_CONFIRM_TRANSFER:
		if ui.HandoffBusy || ui.HandoffConfirmTargetID == "" || (act.TargetDeviceId != "" && act.TargetDeviceId != ui.HandoffConfirmTargetID) {
			return nil
		}
		targetID := ui.HandoffConfirmTargetID
		ui.HandoffConfirmTargetID = ""
		c.runHandoffOp(ctx, security.WorkflowRequest{Kind: security.WorkflowHandoffAuthority, DeviceID: targetID}, true,
			func(ctx *sync.StepContext, _ *security.WorkflowResult) {
				sc.dirty.AccountSecurity = true
				if ui.Status != nil && ui.Status.PendingOp != nil {
					ui.HandoffErrorBanner = warnBanner(text.Msg(text.KeySecurityTransferResultUnverifiedContinueTheOriginalOperation))
				} else {
					ui.HandoffMessageBanner = text.Msg(text.KeySecurityManagementTransferredWaitingForTheSuccessorToCompleteTakeover)
				}
				c.m.sync.RefreshDevices(ctx, true)
			})
	case corev1.HandoffActionKind_HANDOFF_ACTION_KIND_PREPARE_CODE:
		if ui.HandoffBusy {
			return nil
		}
		if c.clientCfg != nil && c.clientCfg.requestStoragePersist {
			ui.HandoffMessageBanner, ui.HandoffErrorBanner, sc.dirty.Handoff = nil, clearBanner, true
			opID, effs := c.requestPersistEffect(secPersistHandoff, "", "")
			sc.handoffWriteOpID = opID
			syncHandoffBusy(sc)
			return effs
		}
		c.prepareHandoffCodeOp(ctx, true)
	case corev1.HandoffActionKind_HANDOFF_ACTION_KIND_SET_CODE_SAVED:
		ui.HandoffCodeSaved = act.Flag
	case corev1.HandoffActionKind_HANDOFF_ACTION_KIND_PUBLISH_OFFER:
		if ui.HandoffBusy || !ui.HandoffCodeSaved {
			return nil
		}
		c.runHandoffOp(ctx, security.WorkflowRequest{Kind: security.WorkflowPublishHandoffOffer}, true,
			func(ctx *sync.StepContext, _ *security.WorkflowResult) {
				sc.dirty.AccountSecurity, ui.HandoffPreparedCode, ui.HandoffCodeSaved = true, "", false
				ui.HandoffMessageBanner = text.Msg(text.KeySecurityRecoveryCodeSavedAndConfirmedWaitingForTheCurrent)
				c.m.sync.RefreshDevices(ctx, true)
			})
	case corev1.HandoffActionKind_HANDOFF_ACTION_KIND_RESTORE_PUBLIC_PROFILE:
		if ui.HandoffBusy || strings.TrimSpace(act.RecoveryCode) == "" {
			return nil
		}
		srv := c.m.sync.SecurityEngine().EffectiveServer()
		c.runHandoffOp(ctx, security.WorkflowRequest{Kind: security.WorkflowCompleteAccountPublicProfile, Server: srv, Code: act.RecoveryCode}, true,
			func(*sync.StepContext, *security.WorkflowResult) {
				ui.HandoffMessageBanner = text.Msg(text.KeySecurityAccountPublicKeyRestored)
			})
	}
	sc.dirty.Handoff = true
	return nil
}
