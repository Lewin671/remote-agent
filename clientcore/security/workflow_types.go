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
	WorkflowPreparePQUpgrade
	WorkflowConfirmPQUpgrade
	WorkflowRefreshPQReadiness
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

// AccountAdopted carries internal in-process details when an account becomes ready.
type AccountAdopted struct {
	Server                string
	DeviceId              string
	AccountId             string
	NeedsRecoveryRotation bool
}

// RecoveryInfo carries internal in-process recovery state.
type RecoveryInfo struct {
	RecoveryId    string
	ReadyMs       int64
	RecoveryPhase corev1.SecurityRecoveryPhase
}

// HandoffCandidate carries an internal verified successor candidate.
type HandoffCandidate struct {
	DeviceId      string
	RecoveryEd    []byte
	RecoveryPQPub []byte
	// AuthorityPQPub is the successor's ML-DSA authority key, taken from its
	// content-key encrypted offer.
	AuthorityPQPub []byte
	DisplayName    string
}

// ExitAdvice carries internal pre-exit risk advice.
type ExitAdvice struct {
	Authority   bool
	Unresolved  bool
	MessageText *corev1.Text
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
	AccountAdopted        *AccountAdopted
	RecoveryCode          string
	ResumedDraft          bool
	CodeSaved             bool
	NeedsRecoveryRotation bool
	Flag                  bool
	Pairing               *corev1.SecurityPairingInfo
	Recovery              *RecoveryInfo
	HandoffCandidates     []*HandoffCandidate
	ExitAdvice            *ExitAdvice
}

// ToProtoEffect converts r to a wire SecurityWorkflowResultEffect for external shell SecurityClients.
func (r *WorkflowResult) ToProtoEffect() *corev1.SecurityWorkflowResultEffect {
	if r == nil {
		return &corev1.SecurityWorkflowResultEffect{}
	}
	return &corev1.SecurityWorkflowResultEffect{
		ActionId:            r.ID,
		Ok:                  r.Ok,
		StructuredErrorCode: r.ErrorCode,
		Retryable:           r.Retryable,
		Uncertain:           r.Uncertain,
		ErrorAction:         r.ErrorAction,
		Status:              r.Status,
		RecoveryCode:        r.RecoveryCode,
		Pairing:             r.Pairing,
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
	case *corev1.SecurityWorkflowActionEvent_PrepareCreation:
		req.Kind = WorkflowPrepareCreation
		req.Server = a.PrepareCreation.GetServer()
		req.StoragePersisted = a.PrepareCreation.GetStoragePersisted()
	case *corev1.SecurityWorkflowActionEvent_ConfirmCreationCodeSaved:
		req.Kind = WorkflowConfirmCreationCodeSaved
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
