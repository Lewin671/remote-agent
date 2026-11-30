package security

import (
	"slices"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// WorkflowKind identifies an in-process security workflow operation.
type WorkflowKind uint8

const (
	WorkflowInvalid WorkflowKind = iota
	WorkflowBootstrap
	WorkflowDismissUpgradeNotice
	WorkflowGetStatus
	WorkflowSyncNow
	WorkflowRenewLease
	WorkflowResumePendingOp
	WorkflowDiscardPendingOp
	WorkflowPrepareCreation
	WorkflowConfirmCreationCodeSaved
	WorkflowContinueCreation
	WorkflowAdoptCreationWithoutCode
	WorkflowRemoveDevice
	WorkflowDeleteMachineRecords
	WorkflowDeleteAccount
	WorkflowPrepareRecoveryRotation
	WorkflowConfirmRecoveryRotation
	WorkflowPrepareHandoffCode
	WorkflowPublishHandoffOffer
	WorkflowHandoffAuthority
	WorkflowListHandoffCandidates
	WorkflowCompleteAccountPublicProfile
	WorkflowStartPairing
	WorkflowPollPairing
	WorkflowApprovePairing
	WorkflowFinishPairingDelivery
	WorkflowCancelPairing
	WorkflowStartJoinPairing
	WorkflowConfirmJoinSAS
	WorkflowCancelJoinPairing
	WorkflowPrepareEmergencyRecovery
	WorkflowContinueRecoverySigning
	WorkflowConfirmRecoveryCodeSaved
	WorkflowResumeRecovery
	WorkflowCompleteRecovery
	WorkflowDiscardUnsignedRecovery
	WorkflowDiscardRejectedRecovery
	WorkflowCheckExitAdvice
	WorkflowClearSecurity
	WorkflowUpdateDeviceMeta
	WorkflowCheckRetainedDenied
	WorkflowRepublishRecoveryObjects
)

// WorkflowRequest is a typed Go security workflow request dispatched to Engine.RunWorkflow.
type WorkflowRequest struct {
	ID               uint64
	Kind             WorkflowKind
	EmitEffect       bool // true only when bridging an external Event_SecurityAction for shell SecurityClient
	Touch            bool
	Force            bool
	AckPublished     bool
	StoragePersisted bool
	SASConfirmed     bool
	ExistingRepair   bool
	DescribeSelfOnly bool
	Server           string
	ExistingServer   string
	SetupToken       string
	Code             string
	RawLink          string
	WebOrigin        string
	PairingID        string
	DeviceID         string
	ReplacesDeviceID string
	AuthToken        string
	Name             string
	Platform         string
	Description      string
	CommitHint       []byte
	RemoveDeviceIDs  []string
}

// WorkflowResult is a typed Go completion returned by Engine.DrainWorkflowResults
// (or TakeWorkflowResult) without serializing through in-process Protobuf effects.
type WorkflowResult struct {
	ID                    uint64
	Ok                    bool
	Meta                  WorkflowMeta
	ErrorCode             corev1.SecurityErrorCode
	Retryable             bool
	Uncertain             bool
	ErrorAction           string
	Status                *corev1.SecurityWorkflowStatus
	AccountAdopted        *corev1.SecurityAccountAdopted
	RecoveryCode          string
	ResumedDraft          bool
	CodeSaved             bool
	NeedsRecoveryRotation bool
	Flag                  bool
	Pairing               *corev1.SecurityPairingInfo
	Recovery              *corev1.SecurityRecoveryInfo
	HandoffCandidates     []*corev1.SecurityHandoffCandidate
	ExitAdvice            *corev1.SecurityExitAdvice
}

// ToProtoEffect converts r to a wire SecurityWorkflowResultEffect for external shell SecurityClients.
func (r *WorkflowResult) ToProtoEffect() *corev1.SecurityWorkflowResultEffect {
	if r == nil {
		return &corev1.SecurityWorkflowResultEffect{}
	}
	return &corev1.SecurityWorkflowResultEffect{
		ActionId:              r.ID,
		Ok:                    r.Ok,
		StructuredErrorCode:   r.ErrorCode,
		Retryable:             r.Retryable,
		Uncertain:             r.Uncertain,
		ErrorAction:           r.ErrorAction,
		Status:                r.Status,
		AccountAdopted:        r.AccountAdopted,
		RecoveryCode:          r.RecoveryCode,
		ResumedDraft:          r.ResumedDraft,
		CodeSaved:             r.CodeSaved,
		NeedsRecoveryRotation: r.NeedsRecoveryRotation,
		Flag:                  r.Flag,
		Pairing:               r.Pairing,
		Recovery:              r.Recovery,
		HandoffCandidates:     r.HandoffCandidates,
		ExitAdvice:            r.ExitAdvice,
	}
}

// WorkflowRequestFromProto converts an external shell SecurityWorkflowActionEvent
// into a typed WorkflowRequest with EmitEffect=true.
func WorkflowRequestFromProto(ev *corev1.SecurityWorkflowActionEvent) WorkflowRequest {
	if ev == nil {
		return WorkflowRequest{}
	}
	req := WorkflowRequest{ID: ev.ActionId, EmitEffect: true}
	switch a := ev.Action.(type) {
	case *corev1.SecurityWorkflowActionEvent_Bootstrap:
		req.Kind = WorkflowBootstrap
	case *corev1.SecurityWorkflowActionEvent_DismissUpgradeNotice:
		req.Kind = WorkflowDismissUpgradeNotice
	case *corev1.SecurityWorkflowActionEvent_GetStatus:
		req.Kind = WorkflowGetStatus
	case *corev1.SecurityWorkflowActionEvent_SyncNow:
		req.Kind = WorkflowSyncNow
		req.Touch = a.SyncNow.GetTouch()
		req.AuthToken = a.SyncNow.GetAuthToken()
	case *corev1.SecurityWorkflowActionEvent_RenewLease:
		req.Kind = WorkflowRenewLease
		req.Force = a.RenewLease.GetFlag()
	case *corev1.SecurityWorkflowActionEvent_ResumePendingOp:
		req.Kind = WorkflowResumePendingOp
	case *corev1.SecurityWorkflowActionEvent_DiscardPendingOp:
		req.Kind = WorkflowDiscardPendingOp
		req.AckPublished = a.DiscardPendingOp.GetFlag()
	case *corev1.SecurityWorkflowActionEvent_PrepareCreation:
		req.Kind = WorkflowPrepareCreation
		req.Server = a.PrepareCreation.GetServer()
		req.StoragePersisted = a.PrepareCreation.GetStoragePersisted()
	case *corev1.SecurityWorkflowActionEvent_ConfirmCreationCodeSaved:
		req.Kind = WorkflowConfirmCreationCodeSaved
	case *corev1.SecurityWorkflowActionEvent_ContinueCreation:
		req.Kind = WorkflowContinueCreation
		req.SetupToken = a.ContinueCreation.GetValue()
	case *corev1.SecurityWorkflowActionEvent_AdoptCreationWithoutCode:
		req.Kind = WorkflowAdoptCreationWithoutCode
	case *corev1.SecurityWorkflowActionEvent_RemoveDevice:
		req.Kind = WorkflowRemoveDevice
		req.DeviceID = a.RemoveDevice.GetDeviceId()
	case *corev1.SecurityWorkflowActionEvent_DeleteMachineRecords:
		req.Kind = WorkflowDeleteMachineRecords
		req.DeviceID = a.DeleteMachineRecords.GetValue()
	case *corev1.SecurityWorkflowActionEvent_DeleteAccount:
		req.Kind = WorkflowDeleteAccount
	case *corev1.SecurityWorkflowActionEvent_PrepareRecoveryRotation:
		req.Kind = WorkflowPrepareRecoveryRotation
	case *corev1.SecurityWorkflowActionEvent_ConfirmRecoveryRotation:
		req.Kind = WorkflowConfirmRecoveryRotation
	case *corev1.SecurityWorkflowActionEvent_PrepareHandoffCode:
		req.Kind = WorkflowPrepareHandoffCode
		req.StoragePersisted = a.PrepareHandoffCode.GetFlag()
	case *corev1.SecurityWorkflowActionEvent_PublishHandoffOffer:
		req.Kind = WorkflowPublishHandoffOffer
	case *corev1.SecurityWorkflowActionEvent_HandoffAuthority:
		req.Kind = WorkflowHandoffAuthority
		req.DeviceID = a.HandoffAuthority.GetValue()
	case *corev1.SecurityWorkflowActionEvent_ListHandoffCandidates:
		req.Kind = WorkflowListHandoffCandidates
	case *corev1.SecurityWorkflowActionEvent_CompleteAccountPublicProfile:
		req.Kind = WorkflowCompleteAccountPublicProfile
		req.Server = a.CompleteAccountPublicProfile.GetServer()
		req.Code = a.CompleteAccountPublicProfile.GetCode()
	case *corev1.SecurityWorkflowActionEvent_StartPairing:
		req.Kind = WorkflowStartPairing
		req.WebOrigin = a.StartPairing.GetWebOrigin()
		req.ReplacesDeviceID = a.StartPairing.GetReplacesDeviceId()
	case *corev1.SecurityWorkflowActionEvent_PollPairing:
		req.Kind = WorkflowPollPairing
		req.PairingID = a.PollPairing.GetValue()
	case *corev1.SecurityWorkflowActionEvent_ApprovePairing:
		req.Kind = WorkflowApprovePairing
		req.PairingID = a.ApprovePairing.GetPairingId()
		req.SASConfirmed = a.ApprovePairing.GetSasConfirmed()
		req.RemoveDeviceIDs = slices.Clone(a.ApprovePairing.GetRemoveDeviceIds())
	case *corev1.SecurityWorkflowActionEvent_FinishPairingDelivery:
		req.Kind = WorkflowFinishPairingDelivery
		req.PairingID = a.FinishPairingDelivery.GetValue()
	case *corev1.SecurityWorkflowActionEvent_CancelPairing:
		req.Kind = WorkflowCancelPairing
		req.PairingID = a.CancelPairing.GetValue()
	case *corev1.SecurityWorkflowActionEvent_StartJoinPairing:
		if s := a.StartJoinPairing; s != nil {
			req.Kind = WorkflowStartJoinPairing
			req.Server = s.Server
			req.Code = s.Code
			req.CommitHint = slices.Clone(s.CommitHint)
			req.ExistingRepair = s.ExistingRepair
			req.ExistingServer = s.ExistingServer
			req.RawLink = s.RawLink
			req.Platform = s.Platform
			req.Description = s.Description
		}
	case *corev1.SecurityWorkflowActionEvent_ConfirmJoinSas:
		req.Kind = WorkflowConfirmJoinSAS
		req.PairingID = a.ConfirmJoinSas.GetValue()
	case *corev1.SecurityWorkflowActionEvent_CancelJoinPairing:
		req.Kind = WorkflowCancelJoinPairing
		req.PairingID = a.CancelJoinPairing.GetValue()
	case *corev1.SecurityWorkflowActionEvent_PrepareEmergencyRecovery:
		req.Kind = WorkflowPrepareEmergencyRecovery
		req.Server = a.PrepareEmergencyRecovery.GetServer()
		req.Code = a.PrepareEmergencyRecovery.GetCode()
	case *corev1.SecurityWorkflowActionEvent_ContinueRecoverySigning:
		req.Kind = WorkflowContinueRecoverySigning
		req.Code = a.ContinueRecoverySigning.GetValue()
	case *corev1.SecurityWorkflowActionEvent_ConfirmRecoveryCodeSaved:
		req.Kind = WorkflowConfirmRecoveryCodeSaved
	case *corev1.SecurityWorkflowActionEvent_ResumeRecovery:
		req.Kind = WorkflowResumeRecovery
	case *corev1.SecurityWorkflowActionEvent_CompleteRecovery:
		req.Kind = WorkflowCompleteRecovery
	case *corev1.SecurityWorkflowActionEvent_DiscardUnsignedRecovery:
		req.Kind = WorkflowDiscardUnsignedRecovery
	case *corev1.SecurityWorkflowActionEvent_DiscardRejectedRecovery:
		req.Kind = WorkflowDiscardRejectedRecovery
	case *corev1.SecurityWorkflowActionEvent_CheckExitAdvice:
		req.Kind = WorkflowCheckExitAdvice
	case *corev1.SecurityWorkflowActionEvent_ClearSecurity:
		req.Kind = WorkflowClearSecurity
	case *corev1.SecurityWorkflowActionEvent_UpdateDeviceMeta:
		if u := a.UpdateDeviceMeta; u != nil {
			req.Kind = WorkflowUpdateDeviceMeta
			req.DeviceID = u.DeviceId
			req.Name = u.Name
			req.Platform = u.Platform
			req.Description = u.Description
			req.DescribeSelfOnly = u.DescribeSelfOnly
		}
	case *corev1.SecurityWorkflowActionEvent_CheckRetainedDenied:
		req.Kind = WorkflowCheckRetainedDenied
	case *corev1.SecurityWorkflowActionEvent_RepublishRecoveryObjects:
		req.Kind = WorkflowRepublishRecoveryObjects
	}
	return req
}

// HasWorkflowResults reports whether any in-process WorkflowResult is queued.
func (e *Engine) HasWorkflowResults() bool {
	return e != nil && e.wf != nil && len(e.wf.completed) > 0
}

// DrainWorkflowResults returns and clears all queued in-process WorkflowResults.
func (e *Engine) DrainWorkflowResults() []WorkflowResult {
	if e == nil || e.wf == nil || len(e.wf.completed) == 0 {
		return nil
	}
	out := e.wf.completed
	e.wf.completed = nil
	return out
}

// TakeWorkflowResult removes and returns the queued in-process WorkflowResult with ID id, if present.
func (e *Engine) TakeWorkflowResult(id uint64) (WorkflowResult, bool) {
	if e == nil || e.wf == nil || id == 0 {
		return WorkflowResult{}, false
	}
	for i, res := range e.wf.completed {
		if res.ID == id {
			e.wf.completed = slices.Delete(e.wf.completed, i, i+1)
			return res, true
		}
	}
	return WorkflowResult{}, false
}

// DiscardWorkflowResultsWhere drops queued in-process WorkflowResults matching pred.
func (e *Engine) DiscardWorkflowResultsWhere(pred func(WorkflowResult) bool) {
	if e == nil || e.wf == nil || len(e.wf.completed) == 0 {
		return
	}
	e.wf.completed = slices.DeleteFunc(e.wf.completed, pred)
}

// HasPendingEffectRoute reports whether an external shell ActionId still awaits Effect_SecurityWorkflowResult.
func (e *Engine) HasPendingEffectRoute(id uint64) bool {
	return e != nil && e.wf != nil && e.wf.emitEffect[id] > 0
}
