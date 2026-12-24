package screens

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// A creation picked up again must not claim that a recovery code is kept when nobody said so.
func TestResumedCreationSaysWhatBecameOfItsRecoveryCode(t *testing.T) {
	const (
		form    = corev1.CreateAccountStep_CREATE_ACCOUNT_STEP_FORM
		backup  = corev1.CreateAccountStep_CREATE_ACCOUNT_STEP_BACKUP_CODE
		missing = corev1.CreateAccountStep_CREATE_ACCOUNT_STEP_MISSING_CODE_ACK
	)
	pending := func(phase security.PendingOpPhase, saved bool) *corev1.SecurityWorkflowStatus {
		return &corev1.SecurityWorkflowStatus{PendingOp: &corev1.SecurityPendingOpSummary{Kind: string(security.PendingOpKindCreate), Phase: string(phase), CodeSaved: saved}}
	}
	for name, tc := range map[string]struct {
		ui       SecurityUIState
		step     corev1.CreateAccountStep
		says     string
		askToken bool
	}{
		"fresh form":             {SecurityUIState{}, form, "", true},
		"code just shown":        {SecurityUIState{CreateRecoveryCode: "code", Status: pending(security.PendingOpPhasePrepared, false)}, backup, "", false},
		"creating failed":        {SecurityUIState{CreateRecoveryCode: "code", CreateBanner: SecurityBannerState{Visible: true}, Status: pending(security.PendingOpPhasePrepared, true)}, backup, "", true},
		"code never confirmed":   {SecurityUIState{Status: pending(security.PendingOpPhasePrepared, false)}, form, text.KeySecurityCreationUnfinishedRecoveryCodeNotSaved, true},
		"code confirmed":         {SecurityUIState{Status: pending(security.PendingOpPhasePrepared, true)}, form, text.KeySecurityRecoveryCodeSavedFinishCreatingTheAccount, true},
		"created, code not kept": {SecurityUIState{Status: pending(security.PendingOpPhasePublished, false)}, missing, text.KeySecurityAccountCreatedRecoveryCodeNotSaved, false},
	} {
		got := BuildOnboarding(&tc.ui).Create
		if got.Step != tc.step || got.GetResumed().GetText().GetKey() != tc.says || got.ShowSetupToken != tc.askToken {
			t.Errorf("%s: step %v, says %q, asks for the token %v", name, got.Step, got.GetResumed().GetText().GetKey(), got.ShowSetupToken)
		}
	}
}
