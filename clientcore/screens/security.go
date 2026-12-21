package screens

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// ExitRisk is Core's internal two-phase exit risk classification (never serialized on the wire).
type ExitRisk uint8

const (
	ExitRiskUnspecified ExitRisk = iota
	ExitRiskOrdinaryMember
	ExitRiskOnlyManager
	ExitRiskUnresolvedSecurityOp
	ExitRiskUnfinishedJoin
	ExitRiskCorruptForceReset
)

// SecurityBannerState stores a banner produced by security UI actions.
type SecurityBannerState struct {
	Visible bool
	Tone    corev1.SecurityBannerTone
	Text    *corev1.Text
	Action  corev1.SecurityBannerAction
}

// SecurityExitState stores the active exit confirmation flow state.
type SecurityExitState struct {
	Intent            corev1.ExitIntentKind
	Step              corev1.ExitConfirmStep
	Risk              ExitRisk
	Confirmed         bool
	Server            string
	AdviceMessage     *corev1.Text
	ErrorText         *corev1.Text
	PushOpID          uint64
	PushRpcOpID       uint64
	PushSyncOpID      uint64
	CacheOpID         uint64
	PreserveServer    string
	SkipClearSecurity bool
	SecurityCleared   bool
}

// SecurityUIState stores all Core-owned pre-login, pairing, recovery, handoff, and exit UI state.
type SecurityUIState struct {
	Initialized bool

	Stage                   corev1.AppRootStage
	BootstrapErrText        *corev1.Text
	BootstrapCanRetry       bool
	BootstrapCanReset       bool
	RetainedServer          string
	RemovalVerified         bool
	RemovedVerifyBusy       bool
	RemovedVerifyResultText *corev1.Text

	Status *corev1.SecurityWorkflowStatus

	// Onboarding
	Mode                   corev1.OnboardingMode
	EntryDefaultServer     string
	CreateServerInput      string
	CreateRecoveryCode     string
	CreateCodeSaved        bool
	CreateHasPersist       bool
	CreateStoragePersisted bool
	CreateBusy             bool
	CreateBanner           SecurityBannerState
	CreateMissingCodeAck   bool

	JoinStep                corev1.JoinPairingStep
	JoinExistingRepair      bool
	JoinExistingServer      string
	JoinPendingRegistration bool
	JoinCodeDigits          string
	JoinServerInput         string
	JoinCommitHint          []byte
	JoinRawLink             string
	JoinPairingID           string
	JoinSASEmoji            []string
	JoinRegistering         bool
	JoinBusy                bool
	JoinBanner              SecurityBannerState

	RecPhase            corev1.SecurityRecoveryPhase
	RecServerInput      string
	RecNewCode          string
	RecCodeSaved        bool
	RecHasPersist       bool
	RecStoragePersisted bool
	RecReadyMs          int64
	RecBusy             bool
	RecBanner           SecurityBannerState

	// AddDevice (initiator pairing)
	AddOpen                  bool
	AddStep                  corev1.AddDeviceStep
	AddReplacesDeviceID      string
	AddReplacesMachineName   string
	AddWebOrigin             string
	AddPairingID             string
	AddRawCode               string
	AddQRURL                 string
	AddExpiresMs             int64
	AddSASEmoji              []string
	AddJoinerKind            v1.DeviceKind
	AddSASConfirmed          bool
	AddUserToggledCandidates bool
	AddReplaceOldLabel       *corev1.Text
	AddReplaceOldHint        *corev1.Text
	AddCandidates            []*corev1.SecurityPairingReplacementCandidate
	AddSelectedRemoveIDs     map[string]bool
	AddRemoveOldWarning      *corev1.Text
	AddBusy                  bool
	AddBanner                SecurityBannerState

	// AccountSecurity
	SecSubpage            corev1.AccountSecuritySubpage
	SecBusy               bool
	SecSuccessNotice      *corev1.Text
	SecErrorBanner        SecurityBannerState
	SecRotationCode       string
	SecRotationCodeSaved  bool
	SecPQUpgradeCode      string
	SecPQUpgradeCodeSaved bool
	DeleteAccountBusy     bool
	DeleteAccountError    *corev1.Text

	// Handoff
	HandoffCandidates       []*security.HandoffCandidate
	HandoffConfirmTargetID  string
	HandoffPreparedCode     string
	HandoffCodeSaved        bool
	HandoffHasPersist       bool
	HandoffStoragePersisted bool
	HandoffBusy             bool
	HandoffMessageBanner    *corev1.Text
	HandoffErrorBanner      SecurityBannerState

	// Exit confirmation
	Exit SecurityExitState
}

// SecurityViewContext provides lightweight read-only lookups from sync/world needed by security VM builders.
type SecurityViewContext struct {
	NowMs               int64
	SyncLoaded          bool
	SyncIsManager       bool
	SyncLeaseEndMs      int64
	SyncRecoveryPending bool
	SyncRecoveryReadyMs int64
	SyncRecoveryStale   bool
	SelfDeviceID        string
	Devices             []*world.SyncDevice
	ManagerDisplay      *corev1.Text
	MachineDisplayName  func(id string) string
	// MachineLastSeen reports when a computer was last online, from the
	// machine list: the directory does not track it for computers.
	MachineLastSeen func(id string) (lastSeenMs int64, online bool)
	IsDemo          bool
	PQEnabled       bool
	PQReadiness     security.PQReadinessInfo
}

// FormatSpacedPairingCode formats an 8-digit pairing code as "1234 5678" (or returns trimmed partial digits).
func FormatSpacedPairingCode(digits string) string {
	clean := NormalizePairingCodeDigits(digits)
	if len(clean) <= 4 {
		return clean
	}
	return clean[:4] + " " + clean[4:]
}

// NormalizePairingCodeDigits strips non-digits and clamps to 8 digits.
func NormalizePairingCodeDigits(raw string) string {
	var b strings.Builder
	b.Grow(8)
	for i := 0; i < len(raw) && b.Len() < 8; i++ {
		if raw[i] >= '0' && raw[i] <= '9' {
			b.WriteByte(raw[i])
		}
	}
	return b.String()
}

// DecorateWorkflowResult populates localized corev1.Text fields on an in-process
// security.WorkflowResult (matching DecorateSecurityEffects) and returns its error Text when !res.Ok.
func DecorateWorkflowResult(
	res *security.WorkflowResult,
	bootErr security.BootstrapErrorMeta,
	nowMs int64,
) *corev1.Text {
	if res == nil {
		return nil
	}
	bootErrText := SecurityWorkflowReasonText(bootErr.Reason, bootErr.Raw)
	decorateSecurityStatus(res.Status, bootErrText)
	if res.Pairing != nil {
		if len(res.Pairing.ReplacementCandidates) > 0 {
			for _, cand := range res.Pairing.ReplacementCandidates {
				if cand != nil {
					cand.LastActiveText = FormatCandidateLastActive(cand.LastSeenMs, nowMs)
				}
			}
			res.Pairing.ReplaceOldLabel = text.Msg(text.KeySecurityAlsoRemoveOldDevices)
			res.Pairing.ReplaceOldHint = text.Msg(text.KeySecurityAlsoRemoveOldDevicesHint)
		}
		if res.Pairing.Delivered && res.Status != nil && len(res.Status.PendingRemoveDeviceIds) > 0 {
			res.Pairing.RemoveOldNotice = text.Msg(
				text.KeySecurityOldDevicesRemovalIncomplete,
				text.Int("count", int64(len(res.Status.PendingRemoveDeviceIds))),
			)
		}
	}
	if res.ExitAdvice != nil {
		exitReason := res.Meta.ExitReason
		if exitReason == security.ExitAdviceNone {
			switch {
			case res.ExitAdvice.Unresolved:
				exitReason = security.ExitAdviceUnresolvedOp
			case res.ExitAdvice.Authority:
				exitReason = security.ExitAdviceOnlyManagingClient
			default:
				exitReason = security.ExitAdviceDefault
			}
		}
		res.ExitAdvice.MessageText = SecurityExitAdviceText(exitReason)
	}
	if !res.Ok {
		return SecurityWorkflowReasonText(res.Meta.ErrReason, res.Meta.ErrRaw)
	}
	return nil
}

// DeriveRecoveryPhase maps live RecoveryInfo and/or persisted pendingOp into
// Core's single SecurityRecoveryPhase enum.
func DeriveRecoveryPhase(rec *security.RecoveryInfo, pendingOp *corev1.SecurityPendingOpSummary) corev1.SecurityRecoveryPhase {
	if rec != nil && rec.RecoveryPhase != corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_UNSPECIFIED {
		return rec.RecoveryPhase
	}
	if security.SummaryOpKind(pendingOp) == security.PendingOpKindRecovery {
		switch {
		case pendingOp.Rejected:
			return corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_REJECTED
		case !pendingOp.Signed:
			return corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_UNSIGNED_DRAFT
		default:
			return corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_SUBMITTED_WAITING
		}
	}
	return corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_FORM
}

func securityBannerActionLabel(act corev1.SecurityBannerAction) *corev1.Text {
	switch act {
	case corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY:
		return text.Msg(text.KeyCommonRetry)
	case corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_REFILL:
		return text.Msg(text.KeySecurityReEnter)
	case corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RESTART:
		return text.Msg(text.KeySecurityStartOver)
	default:
		return nil
	}
}

func buildSecurityBanner(b SecurityBannerState) *corev1.SecurityBannerView {
	if !b.Visible || text.IsEmpty(b.Text) {
		return nil
	}
	return &corev1.SecurityBannerView{Visible: true, Tone: b.Tone, Text: b.Text, Action: b.Action, ActionLabel: securityBannerActionLabel(b.Action)}
}

func makeBanner(tone corev1.SecurityBannerTone, msg *corev1.Text, act corev1.SecurityBannerAction) SecurityBannerState {
	return SecurityBannerState{Visible: true, Tone: tone, Text: msg, Action: act}
}

func coalesceMsg(t, fallback *corev1.Text) *corev1.Text {
	if !text.IsEmpty(t) {
		return t
	}
	return fallback
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// BuildJoinBannerState classifies a pairing join error into a structured SecurityBannerState.
// Never inspects English text; relies on structured SecurityErrorCode, WorkflowReason, and flags.
func BuildJoinBannerState(
	errText *corev1.Text,
	code corev1.SecurityErrorCode,
	reason security.WorkflowReason,
	retryable, uncertain bool,
	errAction string,
) SecurityBannerState {
	const (
		warnTone     = corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN
		errTone      = corev1.SecurityBannerTone_SECURITY_BANNER_TONE_ERROR
		actionRefill = "refill"
		actionRetry  = "retry"
	)
	if code == corev1.SecurityErrorCode_SECURITY_ERROR_CODE_CLOCK_SKEWED || reason == security.WorkflowReasonClockBehind {
		return makeBanner(warnTone, text.Msg(text.KeySecurityThisDeviceSClockIsBehindTheManagingClient), corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY)
	}
	if code == corev1.SecurityErrorCode_SECURITY_ERROR_CODE_CAPACITY || reason == security.WorkflowReasonSecurityChainFull {
		return makeBanner(errTone, text.Msg(text.KeySecurityTheAccountSStateChainIsTooLongTo), corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_NONE)
	}
	msg := coalesceMsg(coalesceMsg(errText, SecurityWorkflowReasonText(reason, "")), text.Msg(text.KeyErrorsCommandFailed))
	if errAction == actionRefill || code == corev1.SecurityErrorCode_SECURITY_ERROR_CODE_NOT_FOUND || code == corev1.SecurityErrorCode_SECURITY_ERROR_CODE_INVALID {
		return makeBanner(errTone, msg, corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_REFILL)
	}
	if uncertain || retryable || errAction == actionRetry || code == corev1.SecurityErrorCode_SECURITY_ERROR_CODE_UNAVAILABLE {
		return makeBanner(warnTone, msg, corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY)
	}
	return makeBanner(errTone, msg, corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RESTART)
}

// CoreShellRequirements returns Core's unified calendar history spans.
func CoreShellRequirements() *corev1.CoreShellRequirements {
	return &corev1.CoreShellRequirements{
		CalendarMonthHistory: lists.CalendarMonthHistory,
		CalendarDayHistory:   lists.CalendarDayHistory,
	}
}

// BuildRemovedDeviceView projects the removed/unverified-login screen copy and gates.
func BuildRemovedDeviceView(verified bool, server string, hasPending, busy bool, verifyResult *corev1.Text) *corev1.RemovedDeviceView {
	title, body := text.Msg(text.KeySettingsCannotSignInToTheRelayRightNow), text.Msg(text.KeySettingsTheDeviceMayHaveBeenRemovedTheServiceReset)
	if verified {
		title, body = text.Msg(text.KeySettingsThisDeviceWasRemovedFromTheAccount), text.Msg(text.KeySettingsSignedAccountStateConfirmsThisDeviceWasRemovedSessions)
	}
	var verifyLabel *corev1.Text
	if hasPending {
		verifyLabel = text.Msg(text.KeySettingsVerifyAndContinueSecurityOperation)
	}
	return &corev1.RemovedDeviceView{
		RemovalVerified: verified, Server: server, HasPendingOp: hasPending, CanVerifyPending: hasPending && !busy,
		Busy: busy, VerifyResultText: verifyResult, CanRetryLogin: !verified,
		Title: title, Body: body, VerifyPendingLabel: verifyLabel,
	}
}

// BuildAppRoot builds Screen 50 (AppRootViewModel).
func BuildAppRoot(ui *SecurityUIState) *corev1.AppRootViewModel {
	if ui == nil {
		return &corev1.AppRootViewModel{
			Stage:             corev1.AppRootStage_APP_ROOT_STAGE_LOADING,
			ShellRequirements: CoreShellRequirements(),
		}
	}
	stage := ui.Stage
	if stage == corev1.AppRootStage_APP_ROOT_STAGE_UNSPECIFIED {
		stage = corev1.AppRootStage_APP_ROOT_STAGE_LOADING
	}
	vm := &corev1.AppRootViewModel{
		Stage:             stage,
		ShellRequirements: CoreShellRequirements(),
	}
	if ui.Status != nil {
		vm.Server, vm.DeviceId, vm.AccountId, vm.IsManager = ui.Status.Server, ui.Status.DeviceId, ui.Status.AccountId, ui.Status.IsAuthority
	}
	vm.Server = firstNonEmpty(vm.Server, ui.RetainedServer)

	switch stage {
	case corev1.AppRootStage_APP_ROOT_STAGE_BOOTSTRAP_ERROR:
		vm.BootstrapError = &corev1.BootstrapErrorView{
			Message:  coalesceMsg(ui.BootstrapErrText, text.Msg(text.KeyErrorsThisDeviceSSecurityStateCouldNotBeVerified)),
			CanRetry: ui.BootstrapCanRetry,
			CanReset: ui.BootstrapCanReset,
		}
	case corev1.AppRootStage_APP_ROOT_STAGE_RETAINED_DENIED:
		vm.RetainedDenied = &corev1.RetainedDeniedView{
			Server:                 firstNonEmpty(ui.RetainedServer, vm.Server),
			ShowLegacyRepairBanner: ui.Status != nil && ui.Status.LegacyRepairNotice,
		}
	case corev1.AppRootStage_APP_ROOT_STAGE_REMOVED:
		hasPending := ui.Status != nil && ui.Status.PendingOp != nil
		vm.Removed = BuildRemovedDeviceView(ui.RemovalVerified, vm.Server, hasPending, ui.RemovedVerifyBusy, ui.RemovedVerifyResultText)
	}
	return vm
}

// BuildOnboarding builds Screen 51 (OnboardingViewModel).
func BuildOnboarding(ui *SecurityUIState) *corev1.OnboardingViewModel {
	if ui == nil {
		return &corev1.OnboardingViewModel{Mode: corev1.OnboardingMode_ONBOARDING_MODE_ENTRY}
	}
	mode := ui.Mode
	if mode == corev1.OnboardingMode_ONBOARDING_MODE_UNSPECIFIED {
		mode = corev1.OnboardingMode_ONBOARDING_MODE_ENTRY
	}
	var pendingOp *corev1.SecurityPendingOpSummary
	var legacy bool
	var bootKind corev1.SecurityBootstrapKind
	if ui.Status != nil {
		pendingOp = ui.Status.PendingOp
		legacy = ui.Status.LegacyRepairNotice
		bootKind = ui.Status.Bootstrap
	}
	hasCreatePending := security.SummaryOpKind(pendingOp) == security.PendingOpKindCreate
	hasRecoveryPending := security.SummaryOpKind(pendingOp) == security.PendingOpKindRecovery

	canBack := false
	switch mode {
	case corev1.OnboardingMode_ONBOARDING_MODE_CREATE:
		canBack = !hasCreatePending && !ui.CreateBusy && ui.CreateRecoveryCode == ""
	case corev1.OnboardingMode_ONBOARDING_MODE_JOIN:
		canBack = !ui.JoinExistingRepair && !ui.JoinPendingRegistration && ui.JoinStep == corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM && !ui.JoinBusy
	case corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY:
		canBack = !hasRecoveryPending && !ui.RecBusy
	}

	return &corev1.OnboardingViewModel{
		Mode:                   mode,
		CanBack:                canBack,
		ShowLegacyRepairBanner: legacy,
		Create:                 buildCreateAccountView(ui, pendingOp, bootKind),
		Join:                   buildJoinPairingView(ui),
		Recovery:               buildEmergencyRecoveryView(ui, pendingOp),
	}
}

func buildCreateAccountView(ui *SecurityUIState, pendingOp *corev1.SecurityPendingOpSummary, bootKind corev1.SecurityBootstrapKind) *corev1.CreateAccountView {
	hasPendingCreate := security.SummaryOpKind(pendingOp) == security.PendingOpKindCreate
	step := corev1.CreateAccountStep_CREATE_ACCOUNT_STEP_FORM
	switch {
	case ui.CreateRecoveryCode != "":
		step = corev1.CreateAccountStep_CREATE_ACCOUNT_STEP_BACKUP_CODE
	case ui.CreateMissingCodeAck || (hasPendingCreate && security.SummaryOpPhase(pendingOp) == security.PendingOpPhasePublished && !pendingOp.CodeSaved):
		step = corev1.CreateAccountStep_CREATE_ACCOUNT_STEP_MISSING_CODE_ACK
	}
	server := ui.CreateServerInput
	if server == "" && hasPendingCreate && pendingOp.Server != "" {
		server = pendingOp.Server
	}
	canSubmit := !ui.CreateBusy
	switch step {
	case corev1.CreateAccountStep_CREATE_ACCOUNT_STEP_FORM:
		canSubmit = canSubmit && strings.TrimSpace(server) != ""
	case corev1.CreateAccountStep_CREATE_ACCOUNT_STEP_BACKUP_CODE:
		canSubmit = canSubmit && ui.CreateCodeSaved
	}

	return &corev1.CreateAccountView{
		Step:                 step,
		ServerInput:          server,
		RecoveryCode:         ui.CreateRecoveryCode,
		CodeSavedChecked:     ui.CreateCodeSaved,
		HasPersistenceResult: ui.CreateHasPersist,
		StoragePersisted:     ui.CreateStoragePersisted,
		CanSubmit:            canSubmit,
		Busy:                 ui.CreateBusy,
		Banner:               buildSecurityBanner(ui.CreateBanner),
		ShowSetupReset:       hasPendingCreate || bootKind == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_CREATE,
		HasPendingCreate:     hasPendingCreate,
	}
}

func buildJoinPairingView(ui *SecurityUIState) *corev1.JoinPairingView {
	step := ui.JoinStep
	if step == corev1.JoinPairingStep_JOIN_PAIRING_STEP_UNSPECIFIED {
		step = corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM
	}
	digits := NormalizePairingCodeDigits(ui.JoinCodeDigits)
	canSubmit := !ui.JoinBusy && (ui.JoinPendingRegistration ||
		(step == corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM && len(digits) == 8 && strings.TrimSpace(ui.JoinServerInput) != ""))
	primaryLabel := text.Msg(text.KeySecurityJoin)
	if ui.JoinBusy {
		primaryLabel = text.Msg(text.KeySecurityProcessing)
	} else if ui.JoinPendingRegistration {
		primaryLabel = text.Msg(text.KeyCommonRetry)
	}

	return &corev1.JoinPairingView{
		Step:                step,
		IsExistingRepair:    ui.JoinExistingRepair,
		PendingRegistration: ui.JoinPendingRegistration,
		FormattedCode:       FormatSpacedPairingCode(digits),
		ServerInput:         ui.JoinServerInput,
		ServerEditable:      !ui.JoinExistingRepair && step == corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM && !ui.JoinPendingRegistration,
		SasEmoji:            append([]string(nil), ui.JoinSASEmoji...),
		CanSubmit:           canSubmit,
		CanConfirmSas:       step == corev1.JoinPairingStep_JOIN_PAIRING_STEP_COMPARE_SAS && !ui.JoinBusy && len(ui.JoinSASEmoji) > 0,
		CanCancel:           step != corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM && !ui.JoinRegistering && !ui.JoinPendingRegistration,
		Busy:                ui.JoinBusy,
		Banner:              buildSecurityBanner(ui.JoinBanner),
		ShowSetupReset:      ui.JoinPendingRegistration || ui.JoinExistingRepair,
		PrimaryActionLabel:  primaryLabel,
	}
}

// RecoveryNeedsCodeConfirm reports whether a visible new recovery code has not yet been persisted as saved.
func RecoveryNeedsCodeConfirm(ui *SecurityUIState) bool {
	if ui == nil || ui.RecNewCode == "" || ui.Status == nil {
		return false
	}
	po := ui.Status.PendingOp
	if security.SummaryOpKind(po) != security.PendingOpKindRecovery || po.CodeSaved {
		return false
	}
	phase := ui.RecPhase
	if phase == corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_UNSPECIFIED {
		phase = DeriveRecoveryPhase(nil, po)
	}
	return phase != corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_REJECTED
}

func buildEmergencyRecoveryView(ui *SecurityUIState, pendingOp *corev1.SecurityPendingOpSummary) *corev1.EmergencyRecoveryView {
	hasPendingRec := security.SummaryOpKind(pendingOp) == security.PendingOpKindRecovery
	phase := ui.RecPhase
	if phase == corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_UNSPECIFIED {
		phase = DeriveRecoveryPhase(nil, pendingOp)
	}
	readyMs := ui.RecReadyMs
	if readyMs == 0 && hasPendingRec {
		readyMs = pendingOp.RecoveryReadyMs
	}
	server := ui.RecServerInput
	if server == "" && hasPendingRec && pendingOp.Server != "" {
		server = pendingOp.Server
	}

	codeSavedPersisted := hasPendingRec && pendingOp.CodeSaved
	newCode := ui.RecNewCode
	if phase == corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_REJECTED {
		newCode = ""
	}
	needsConfirm := hasPendingRec && phase != corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_REJECTED && !codeSavedPersisted && newCode != ""
	codeReady := !needsConfirm || ui.RecCodeSaved

	var backupStatus, statusHint, primaryLabel, secondaryLabel *corev1.Text
	if phase != corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_FORM && phase != corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_REJECTED {
		backupStatus = text.Msg(text.KeySecurityTheOriginalRecoveryDraftIsPreservedTheNewRecovery)
		if codeSavedPersisted {
			backupStatus = text.Msg(text.KeySecurityAndroidNewRecoveryCodeConfirmedSavedOffline)
		} else if newCode != "" {
			backupStatus = text.Msg(text.KeySecurityRecoveryNewCodeSaveAndVetoNotice)
		}
	}

	statusTone := corev1.SecurityBannerTone_SECURITY_BANNER_TONE_INFO
	var primaryAct, secondaryAct corev1.OnboardingRecoveryActionKind
	var canPrimary, canSecondary bool
	switch phase {
	case corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_FORM:
		statusHint = text.Msg(text.KeySecurityAfterSubmissionWait48HoursTheCurrentManagingClient)
		primaryAct, primaryLabel, canPrimary = corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_PREPARE, text.Msg(text.KeySecurityPrepareRecovery), strings.TrimSpace(server) != "" && !ui.RecBusy
	case corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_UNSIGNED_DRAFT:
		statusHint = text.Msg(text.KeySecurityTheOriginalRecoveryDraftIsPreservedTheNewRecovery)
		primaryAct, primaryLabel, canPrimary = corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_CONTINUE_SIGNING, text.Msg(text.KeySecurityContinueOriginalDraft), !ui.RecBusy
		secondaryAct, secondaryLabel, canSecondary = corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_DISCARD_UNSIGNED, text.Msg(text.KeySecurityAbandonUnsignedDraft), !ui.RecBusy
	case corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_SUBMITTED_WAITING:
		statusTone = corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN
		statusHint = text.Msg(text.KeySecurityRecoveryRequestPending)
		if readyMs > 0 {
			statusHint = text.Msg(text.KeySecurityRecoveryRequestPendingEligibleAt, text.ArgTimestamp("value", readyMs, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME))
		}
		primaryAct, primaryLabel, canPrimary = corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT, text.Msg(text.KeySecuritySubmitOrCheckOriginalRecovery), codeReady && !ui.RecBusy
	case corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE:
		statusHint = text.Msg(text.KeySecurityAndroidRecoveryCanNowBeCompleted)
		if readyMs > 0 {
			statusHint = text.Msg(text.KeySecurityRecoveryRequestPendingEligibleAt, text.ArgTimestamp("value", readyMs, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME))
		}
		primaryAct, primaryLabel, canPrimary = corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE, text.Msg(text.KeySecurityCompleteRecovery), codeReady && !ui.RecBusy
		secondaryAct, secondaryLabel, canSecondary = corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT, text.Msg(text.KeySecuritySubmitOrCheckOriginalRecovery), codeReady && !ui.RecBusy
	case corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_REJECTED:
		statusTone = corev1.SecurityBannerTone_SECURITY_BANNER_TONE_ERROR
		statusHint = text.Msg(text.KeySecurityRecoveryRejectedNewCodeInvalid)
		primaryAct, primaryLabel, canPrimary = corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_DISCARD_REJECTED, text.Msg(text.KeySecurityApplyAgain), !ui.RecBusy
	}
	if ui.RecBusy && primaryAct != corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_UNSPECIFIED {
		primaryLabel = text.Msg(text.KeySecurityProcessing)
	}

	return &corev1.EmergencyRecoveryView{
		Phase: phase, ServerInput: server, NewRecoveryCode: newCode, CodeSavedChecked: ui.RecCodeSaved || codeSavedPersisted,
		HasPersistenceResult: ui.RecHasPersist, StoragePersisted: ui.RecStoragePersisted, ReadyMs: readyMs,
		StatusHintText: statusHint, StatusTone: statusTone, BackupStatusText: backupStatus,
		CanConfirmCodeSaved: needsConfirm && !ui.RecBusy,
		NeedsOldCodeInput:   phase == corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_FORM || phase == corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_UNSIGNED_DRAFT,
		PrimaryAction:       primaryAct, PrimaryActionLabel: primaryLabel, CanPrimaryAction: canPrimary,
		SecondaryAction: secondaryAct, SecondaryActionLabel: secondaryLabel, CanSecondaryAction: canSecondary,
		Busy: ui.RecBusy, Banner: buildSecurityBanner(ui.RecBanner), ShowSetupReset: hasPendingRec,
	}
}

// BuildAddDevice builds Screen 52 (AddDeviceViewModel).
func BuildAddDevice(ui *SecurityUIState, vc SecurityViewContext) *corev1.AddDeviceViewModel {
	if ui == nil {
		return &corev1.AddDeviceViewModel{Step: corev1.AddDeviceStep_ADD_DEVICE_STEP_IDLE}
	}
	isManager := vc.SyncIsManager
	if ui.Status != nil {
		isManager = ui.Status.IsAuthority
	}
	vm := &corev1.AddDeviceViewModel{
		ReplacesDeviceId:    ui.AddReplacesDeviceID,
		RawCode:             ui.AddRawCode,
		FormattedCode:       FormatSpacedPairingCode(ui.AddRawCode),
		QrUrl:               ui.AddQRURL,
		ExpiresMs:           ui.AddExpiresMs,
		SasEmoji:            append([]string(nil), ui.AddSASEmoji...),
		JoinerKind:          ui.AddJoinerKind,
		SasConfirmedChecked: ui.AddSASConfirmed,
		ReplaceOldLabel:     ui.AddReplaceOldLabel,
		ReplaceOldHint:      ui.AddReplaceOldHint,
		RemoveOldWarning:    ui.AddRemoveOldWarning,
		Busy:                ui.AddBusy,
		Banner:              buildSecurityBanner(ui.AddBanner),
	}
	if ui.AddReplacesDeviceID != "" {
		name := ui.AddReplacesMachineName
		if name == "" && vc.MachineDisplayName != nil {
			name = vc.MachineDisplayName(ui.AddReplacesDeviceID)
		}
		if name != "" {
			vm.ReplacesMachineName = text.Plain(name)
		}
	}
	if !isManager {
		vm.Step = corev1.AddDeviceStep_ADD_DEVICE_STEP_NOT_MANAGER
		vm.NonManagerHint = text.Msg(text.KeySecurityAddOnAuthority, text.ArgText("name", coalesceMsg(vc.ManagerDisplay, text.Msg(text.KeySecurityClient))))
		return vm
	}

	step := ui.AddStep
	if step == corev1.AddDeviceStep_ADD_DEVICE_STEP_UNSPECIFIED {
		step = corev1.AddDeviceStep_ADD_DEVICE_STEP_IDLE
	}
	vm.Step = step
	if ui.AddExpiresMs > 0 {
		vm.ValidUntilText = text.Msg(text.KeySecurityPairValidUntil, text.ArgTimestamp("time", ui.AddExpiresMs, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
	}
	if len(ui.AddCandidates) > 0 {
		vm.ReplaceOldLabel = coalesceMsg(vm.ReplaceOldLabel, text.Msg(text.KeySecurityAlsoRemoveOldDevices))
		vm.ReplaceOldHint = coalesceMsg(vm.ReplaceOldHint, text.Msg(text.KeySecurityAlsoRemoveOldDevicesHint))
		vm.ReplacementCandidates = make([]*corev1.PairingCandidateItemView, 0, len(ui.AddCandidates))
		for _, c := range ui.AddCandidates {
			if c == nil || c.DeviceId == "" {
				continue
			}
			title := firstNonEmpty(c.DisplayName, c.Description, c.ShortId)
			var sub *corev1.Text
			if c.LastSeenMs > 0 && vc.NowMs > 0 {
				sub = FormatCandidateLastActive(c.LastSeenMs, vc.NowMs)
			} else {
				sub = coalesceMsg(c.LastActiveText, FormatCandidateLastActive(c.LastSeenMs, vc.NowMs))
			}
			if c.ShortId != "" && c.ShortId != title {
				sub = text.JoinLiteral(" · ", text.Plain(c.ShortId), sub)
			}
			vm.ReplacementCandidates = append(vm.ReplacementCandidates, &corev1.PairingCandidateItemView{
				DeviceId: c.DeviceId, Title: title, Subtitle: sub, Selected: ui.AddSelectedRemoveIDs[c.DeviceId],
			})
		}
	}

	vm.CanGenerate = !ui.AddBusy && (step == corev1.AddDeviceStep_ADD_DEVICE_STEP_IDLE || step == corev1.AddDeviceStep_ADD_DEVICE_STEP_DONE || step == corev1.AddDeviceStep_ADD_DEVICE_STEP_FAILED)
	vm.CanApprove = !ui.AddBusy && step == corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS && ui.AddSASConfirmed && len(ui.AddSASEmoji) > 0
	vm.CanCancel = !ui.AddBusy && (step == corev1.AddDeviceStep_ADD_DEVICE_STEP_WAITING_JOINER || step == corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS)
	vm.CanRetry = !ui.AddBusy && (step == corev1.AddDeviceStep_ADD_DEVICE_STEP_FAILED || step == corev1.AddDeviceStep_ADD_DEVICE_STEP_DELIVERING)
	return vm
}

// EvaluatePendingOpDiscard decides whether a pending security operation may be discarded
// and whether discarding requires explicit user confirmation.
// Matches clientcore/security discardPendingTask invariants so the UI never offers a button
// that the workflow would reject with ErrStale, and enforces unanimous confirmation on offers.
func EvaluatePendingOpDiscard(p *corev1.SecurityPendingOpSummary) (canDiscard bool, requiresConfirm bool) {
	if p == nil || security.SummaryOpPhase(p) != security.PendingOpPhasePrepared {
		return false, false
	}
	switch security.SummaryOpKind(p) {
	case security.PendingOpKindOffer:
		// Unanimous policy across Web/Android/iOS: abandoning an offer always requires confirmation.
		return true, true
	case security.PendingOpKindState:
		if p.Signed || p.HasDelivery {
			return false, false
		}
		act := security.SummaryOpAction(p)
		if act == security.PendingOpActionRecovery && p.CodeSaved {
			return false, false
		}
		return true, false
	default:
		return false, false
	}
}

// BuildAccountSecurity builds Screen 53 (AccountSecurityViewModel).
func BuildAccountSecurity(ui *SecurityUIState, vc SecurityViewContext) *corev1.AccountSecurityViewModel {
	if ui == nil {
		ui = &SecurityUIState{}
	}
	sub := ui.SecSubpage
	if sub == corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_UNSPECIFIED {
		sub = corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW
	}
	st := ui.Status
	isManager := vc.SyncIsManager
	leaseEndMs := vc.SyncLeaseEndMs
	var pendingOp *corev1.SecurityPendingOpSummary
	if st != nil {
		isManager = st.IsAuthority
		leaseEndMs = st.LeaseEndMs
		pendingOp = st.PendingOp
	}
	mgrDisplay := vc.ManagerDisplay
	if isManager {
		mgrDisplay = text.Msg(text.KeySecurityThisDevice)
	} else if text.IsEmpty(mgrDisplay) {
		mgrDisplay = text.Msg(text.KeySecurityClient)
	}

	var leaseExpiryText *corev1.Text
	switch {
	case st == nil && !vc.SyncLoaded:
		leaseExpiryText = text.Msg(text.KeySecurityReading)
	case leaseEndMs <= 0:
		leaseExpiryText = text.Msg(text.KeySecurityRemoteControlExpiryNotReceivedYet)
	default:
		leaseExpiryText = text.Time(leaseEndMs, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME)
	}

	leaseAdvice := leaseRenewalAdvice(st != nil || vc.SyncLoaded, isManager, mgrDisplay)
	canOpenHandoff := isManager || canPrepareHandoff(isManager, vc.SelfDeviceID, vc.Devices)

	preparedCode := ui.SecRotationCode
	codeSavedChecked := ui.SecRotationCodeSaved
	canPublishRotation := isManager && ui.SecRotationCode != "" && ui.SecRotationCodeSaved && !ui.SecBusy
	if sub == corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_UPGRADE_PQ {
		preparedCode = ui.SecPQUpgradeCode
		codeSavedChecked = ui.SecPQUpgradeCodeSaved
		canPublishRotation = isManager && ui.SecPQUpgradeCode != "" && ui.SecPQUpgradeCodeSaved && !ui.SecBusy
	}

	vm := &corev1.AccountSecurityViewModel{
		Subpage:            sub,
		IsManager:          isManager,
		ManagerDisplay:     mgrDisplay,
		LeaseEndMs:         leaseEndMs,
		LeaseExpiryText:    leaseExpiryText,
		LeaseRenewalAdvice: leaseAdvice,
		CanRenewNow:        isManager && !ui.SecBusy,
		CanOpenRecovery:    isManager,
		CanOpenHandoff:     canOpenHandoff,
		SuccessNotice:      ui.SecSuccessNotice,
		ErrorBanner:        buildSecurityBanner(ui.SecErrorBanner),
		PreparedCode:       preparedCode,
		CodeSavedChecked:   codeSavedChecked,
		CanPrepareRotation: isManager && ui.SecRotationCode == "" && !ui.SecBusy && pendingOp == nil,
		CanPublishRotation: canPublishRotation,
		Busy:               ui.SecBusy,
		CanDeleteAccount:   isManager && !vc.IsDemo,
		DeleteAccountBusy:  ui.DeleteAccountBusy,
		DeleteAccountError: ui.DeleteAccountError,
		PqUpgrade:          buildPQUpgradeCard(ui, vc, isManager, pendingOp != nil),
	}

	recPending := vc.SyncRecoveryPending
	recReadyMs := vc.SyncRecoveryReadyMs
	recStale := vc.SyncRecoveryStale
	var takingOver, needsRotation bool
	var pendingRemoveNotice, authorityErr *corev1.Text
	if st != nil {
		recPending = st.RecoveryPending
		recReadyMs = st.RecoveryReadyMs
		recStale = st.RecoveryStatusStale
		takingOver = st.TakingOver
		needsRotation = st.NeedsRecoveryCodeRotation
		pendingRemoveNotice = st.PendingRemoveNotice
		authorityErr = st.ErrorText
	}
	vm.OverviewBanners, vm.RotationNotice = buildAccountSecurityBanners(
		isManager, recPending, recReadyMs, recStale, takingOver, needsRotation, pendingRemoveNotice, authorityErr,
	)

	if pendingOp != nil {
		vm.HasPendingOp = true
		vm.PendingOp = buildAccountSecurityPendingOp(pendingOp, ui.SecBusy)
	}

	return vm
}

func buildAccountSecurityBanners(
	isManager, recPending bool,
	recReadyMs int64,
	recStale, takingOver, needsRotation bool,
	pendingRemoveNotice, authorityErr *corev1.Text,
) (overview []*corev1.AccountSecurityBannerView, rotationNotice *corev1.Text) {
	// Strict security risk priority:
	// 1. Active recovery takeover (vetoable by manager)
	// 2. Stale recovery check on manager (cannot confirm absence of takeover)
	// 3. Active authority takeover completion (keep foreground until lease renews)
	// 4. Unconfirmed recovery code backup
	// 5. Unfinished device removal
	// 6. Authority state/sync error
	if recPending {
		b := &corev1.AccountSecurityBannerView{
			Tone: corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN,
			Text: buildRecoveryBannerText(isManager, recReadyMs),
		}
		if isManager {
			b.Action = corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_OPEN_ROTATE_RECOVERY
			b.ActionLabel = text.Msg(text.KeySecurityReject)
			rotationNotice = b.Text
		}
		overview = append(overview, b)
	} else if isManager && recStale {
		txt := text.Msg(text.KeySecuritySecurityStateMayBeOutOfDateConnectAnd)
		overview = append(overview, &corev1.AccountSecurityBannerView{
			Tone: corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN,
			Text: txt,
		})
		rotationNotice = txt
	}
	if takingOver {
		overview = append(overview, &corev1.AccountSecurityBannerView{
			Tone: corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN,
			Text: text.Msg(text.KeySecurityCompletingTakeoverKeepThisPageInTheForegroundAnd),
		})
	}
	if needsRotation {
		b := &corev1.AccountSecurityBannerView{
			Tone: corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN,
			Text: text.Msg(text.KeySecurityTheNewRecoveryCodeBackupIsUnconfirmedReplaceThe),
		}
		if isManager {
			b.Action = corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_OPEN_ROTATE_RECOVERY
			b.ActionLabel = text.Msg(text.KeySecurityRecoveryCode)
		}
		overview = append(overview, b)
	}
	if !text.IsEmpty(pendingRemoveNotice) {
		overview = append(overview, &corev1.AccountSecurityBannerView{
			Tone:        corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN,
			Text:        pendingRemoveNotice,
			Action:      corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_RETRY_PENDING_REMOVE,
			ActionLabel: text.Msg(text.KeyCommonRetry),
		})
	}
	if !text.IsEmpty(authorityErr) {
		overview = append(overview, &corev1.AccountSecurityBannerView{
			Tone: corev1.SecurityBannerTone_SECURITY_BANNER_TONE_ERROR,
			Text: authorityErr,
		})
	}
	return overview, rotationNotice
}

func buildAccountSecurityPendingOp(p *corev1.SecurityPendingOpSummary, busy bool) *corev1.AccountSecurityPendingOpView {
	canDiscard, reqConfirm := EvaluatePendingOpDiscard(p)
	out := &corev1.AccountSecurityPendingOpView{
		Description:            text.Msg(text.KeySecurityTheSecurityOperationSOutcomeIsUnverifiedContinueThe),
		ContinueLabel:          text.Msg(text.KeySecurityVerifyAndContinue),
		CanContinue:            !busy,
		ShowDiscard:            canDiscard,
		DiscardEnabled:         canDiscard && !busy,
		DiscardRequiresConfirm: reqConfirm,
	}
	if !canDiscard {
		return out
	}
	switch security.SummaryOpKind(p) {
	case security.PendingOpKindOffer:
		out.DiscardLabel = text.Msg(text.KeySecurityAbandonThisSuccessionPreparationSecurity)
		out.DiscardConfirmTitle = text.Msg(text.KeySecurityAbandonThisSuccessionPreparation)
		out.DiscardConfirmBody = text.Msg(text.KeySecurityThePublicKeyMayAlreadyBePublishedAbandoningOnly)
		out.DiscardConfirmOk = text.Msg(text.KeyNewSessionAndroidAbandon)
	case security.PendingOpKindState:
		act := security.SummaryOpAction(p)
		if act == security.PendingOpActionRecovery || act == security.PendingOpActionUpgradePQ {
			out.DiscardLabel = text.Msg(text.KeySecurityAbandonUnpublishedRecoveryCode)
		} else {
			out.DiscardLabel = text.Msg(text.KeySecurityAbandonUnsignedOperation)
		}
	}
	return out
}

// hasHandoffOffer reports whether another trusted client has a management
// handoff offer outstanding.
func hasHandoffOffer(vc SecurityViewContext) bool {
	for _, d := range vc.Devices {
		if d != nil && d.Trusted && d.DeviceID != vc.SelfDeviceID && d.Meta != nil && len(d.Meta.HandoffRecoveryEd) == 32 {
			return true
		}
	}
	return false
}

func buildPQUpgradeCard(ui *SecurityUIState, vc SecurityViewContext, isManager, hasPendingOp bool) *corev1.PqUpgradeCardView {
	if vc.IsDemo {
		return nil
	}
	if !isManager {
		// Members cannot act on the upgrade, but once it is done they show
		// that the account is protected, the same status the manager sees.
		if !vc.PQEnabled {
			return nil
		}
		return &corev1.PqUpgradeCardView{
			Visible:    true,
			Upgraded:   true,
			StatusText: text.Msg(text.KeySecurityPqUpgradeEnabled),
		}
	}
	card := &corev1.PqUpgradeCardView{
		Visible:            true,
		Upgraded:           vc.PQEnabled,
		BlockedByPendingOp: hasPendingOp,
	}
	if vc.PQEnabled {
		card.StatusText = text.Msg(text.KeySecurityPqUpgradeEnabled)
		return card
	}
	r := vc.PQReadiness
	if !r.Known {
		card.StatusText = text.Msg(text.KeySecurityPqUpgradeChecking)
		return card
	}
	if !r.RelaySupported {
		card.RelayUnsupported = true
		card.StatusText = text.Msg(text.KeySecurityPqUpgradeRelayUnsupported)
		return card
	}
	card.ReadyCount = int32(r.ReadyCount)
	card.TotalCount = int32(r.TotalCount)

	byID := make(map[string]*world.SyncDevice, len(vc.Devices))
	for _, d := range vc.Devices {
		if d != nil && d.DeviceID != "" {
			byID[d.DeviceID] = d
		}
	}
	sortedClients := machine.SortClients(vc.Devices, vc.SelfDeviceID)
	for _, id := range pqMembersByRecency(r.UnreadyDeviceIDs, byID, vc) {
		d := byID[id]
		name := pqMemberName(id, d, sortedClients, vc)
		dev := &corev1.PqUpgradeUnreadyDeviceView{
			DeviceId:    id,
			DisplayName: name,
			Kind:        pqMemberKind(d),
			CanRemove:   id != vc.SelfDeviceID && !ui.SecBusy && !hasPendingOp,
		}
		if id == vc.SelfDeviceID {
			dev.Subtitle = text.Msg(text.KeySecurityThisDevice)
		} else {
			dev.Subtitle = FormatCandidateLastActive(pqMemberLastSeen(id, d, vc), vc.NowMs)
		}
		if dev.CanRemove {
			// Same confirmation as removing the device from device management.
			dev.RemoveConfirmTitle = text.Msg(text.KeyProjectsRemoveTitle, text.ArgText("name", name))
			dev.RemoveConfirmText = text.Msg(text.KeySecurityRemovalImmediatelyStopsRemoteAccessFromThisDeviceThe)
			dev.RemoveConfirmOk = text.Msg(text.KeyCommonRemove)
		}
		card.UnreadyDevices = append(card.UnreadyDevices, dev)
	}
	for _, id := range pqMembersByRecency(r.ReadyDeviceIDs, byID, vc) {
		d := byID[id]
		sub := text.Msg(text.KeySecurityPqUpgradeDeviceReady)
		if id == vc.SelfDeviceID {
			sub = text.JoinLiteral(" · ", text.Msg(text.KeySecurityThisDevice), sub)
		}
		card.ReadyDevices = append(card.ReadyDevices, &corev1.PqUpgradeUnreadyDeviceView{
			DeviceId:    id,
			DisplayName: pqMemberName(id, d, sortedClients, vc),
			Kind:        pqMemberKind(d),
			Subtitle:    sub,
		})
	}
	if n := len(card.UnreadyDevices); n > 0 {
		card.UnreadySectionTitle = text.Msg(text.KeySecurityPqUpgradeUnreadySection, text.Int("count", int64(n)))
	}
	if n := len(card.ReadyDevices); n > 0 {
		card.ReadySectionTitle = text.Msg(text.KeySecurityPqUpgradeReadySection, text.Int("count", int64(n)))
	}
	switch {
	case hasPendingOp:
		card.StatusText = text.Msg(text.KeySecurityPqUpgradeBlockedPendingOp)
	case hasHandoffOffer(vc):
		// A successor's offer made before the upgrade carries no PQ keys.
		card.StatusText = text.Msg(text.KeySecurityPqUpgradeBlockedHandoffOffer)
	case len(r.UnreadyDeviceIDs) > 0:
		card.StatusText = text.Msg(
			text.KeySecurityPqUpgradeWaitingDevices,
			text.Int("count", int64(len(r.UnreadyDeviceIDs))),
		)
	case r.TotalCount > 0:
		card.CanStartUpgrade = !ui.SecBusy
		card.StatusText = text.Msg(text.KeySecurityPqUpgradeReady)
	default:
		card.StatusText = text.Msg(text.KeySecurityPqUpgradeChecking)
	}
	return card
}

// pqMembersByRecency orders member IDs for the upgrade card: this device
// first, then by last online, most recent first, so the devices still in use
// (the ones worth updating) come before those that can be removed.
func pqMembersByRecency(ids []string, byID map[string]*world.SyncDevice, vc SecurityViewContext) []string {
	out := slices.Clone(ids)
	lastSeen := make(map[string]int64, len(out))
	for _, id := range out {
		lastSeen[id] = pqMemberLastSeen(id, byID[id], vc)
	}
	selfID := vc.SelfDeviceID
	slices.SortStableFunc(out, func(a, b string) int {
		if (a == selfID) != (b == selfID) {
			if a == selfID {
				return -1
			}
			return 1
		}
		return cmp.Compare(lastSeen[b], lastSeen[a])
	})
	return out
}

// pqMemberLastSeen is when a member was last online: now for a computer
// that is online, the machine list's time for one that is not, and the
// directory's time for a client (the relay stamps clients in use as now).
func pqMemberLastSeen(id string, d *world.SyncDevice, vc SecurityViewContext) int64 {
	if (d == nil || d.Kind == v1.DeviceKind_DEVICE_KIND_MACHINE) && vc.MachineLastSeen != nil {
		if ms, online := vc.MachineLastSeen(id); online && vc.NowMs > 0 {
			return vc.NowMs
		} else if ms > 0 {
			return ms
		}
	}
	if d != nil {
		return d.LastSeenMs
	}
	return 0
}

func pqMemberKind(d *world.SyncDevice) v1.DeviceKind {
	if d == nil {
		return v1.DeviceKind_DEVICE_KIND_UNSPECIFIED
	}
	return d.Kind
}

// pqMemberName names a member the way device management does: a client by
// its readable client name, a computer by its machine name, else a short ID.
func pqMemberName(id string, d *world.SyncDevice, sortedClients []*world.SyncDevice, vc SecurityViewContext) *corev1.Text {
	var name *corev1.Text
	if d != nil && d.Kind == v1.DeviceKind_DEVICE_KIND_CLIENT {
		name = machine.ReadableClientNameText(d, sortedClients)
	}
	if text.IsEmpty(name) && vc.MachineDisplayName != nil {
		if m := vc.MachineDisplayName(id); m != "" {
			name = text.Plain(m)
		}
	}
	if text.IsEmpty(name) {
		short := id
		if len(short) > 8 {
			short = short[:8]
		}
		name = text.Plain(short)
	}
	return name
}

// BuildHandoff builds Screen 54 (HandoffViewModel).
func BuildHandoff(ui *SecurityUIState, vc SecurityViewContext) *corev1.HandoffViewModel {
	if ui == nil {
		ui = &SecurityUIState{}
	}
	st := ui.Status
	isManager := vc.SyncIsManager
	hasPubProfile := true
	hasPublishedOffer := false
	hasPendingOp := false
	if st != nil {
		isManager = st.IsAuthority
		hasPubProfile = st.HasAccountPublicProfile
		hasPublishedOffer = st.HasHandoffOffer
		hasPendingOp = st.PendingOp != nil
	}

	role := corev1.HandoffRole_HANDOFF_ROLE_UNAVAILABLE
	if isManager {
		role = corev1.HandoffRole_HANDOFF_ROLE_OUTGOING_MANAGER
	} else if canPrepareHandoff(isManager, vc.SelfDeviceID, vc.Devices) {
		role = corev1.HandoffRole_HANDOFF_ROLE_INCOMING_CANDIDATE
	}

	vm := &corev1.HandoffViewModel{
		Role:                      role,
		ConfirmingTargetId:        ui.HandoffConfirmTargetID,
		CanRefresh:                role == corev1.HandoffRole_HANDOFF_ROLE_OUTGOING_MANAGER && !ui.HandoffBusy,
		CanTransfer:               role == corev1.HandoffRole_HANDOFF_ROLE_OUTGOING_MANAGER && !ui.HandoffBusy && !hasPendingOp,
		PreparedCode:              ui.HandoffPreparedCode,
		CodeSavedChecked:          ui.HandoffCodeSaved,
		HasPersistenceResult:      ui.HandoffHasPersist,
		StoragePersisted:          ui.HandoffStoragePersisted,
		HasPublishedOffer:         hasPublishedOffer,
		CanPrepareCode:            role == corev1.HandoffRole_HANDOFF_ROLE_INCOMING_CANDIDATE && hasPubProfile && ui.HandoffPreparedCode == "" && !hasPublishedOffer && !hasPendingOp && !ui.HandoffBusy,
		CanPublishOffer:           role == corev1.HandoffRole_HANDOFF_ROLE_INCOMING_CANDIDATE && ui.HandoffPreparedCode != "" && ui.HandoffCodeSaved && !ui.HandoffBusy,
		NeedsPublicProfileRestore: role == corev1.HandoffRole_HANDOFF_ROLE_INCOMING_CANDIDATE && !hasPubProfile,
		Busy:                      ui.HandoffBusy,
		MessageBanner:             ui.HandoffMessageBanner,
		ErrorBanner:               buildSecurityBanner(ui.HandoffErrorBanner),
	}

	// Reuse shared readable client naming from machine for candidate display names.
	if len(ui.HandoffCandidates) > 0 {
		sorted := machine.SortClients(vc.Devices, vc.SelfDeviceID)
		byDeviceName := make(map[string]*corev1.Text)
		for _, d := range sorted {
			if d == nil || d.DeviceID == "" || d.DeviceID == vc.SelfDeviceID || d.Kind != v1.DeviceKind_DEVICE_KIND_CLIENT {
				continue
			}
			if vc.SyncLoaded && !d.Trusted {
				continue
			}
			if d.Meta == nil || len(d.Meta.HandoffRecoveryEd) != 32 {
				continue
			}
			byDeviceName[d.DeviceID] = machine.ReadableClientNameText(d, sorted)
		}
		vm.Candidates = make([]*corev1.HandoffCandidateItemView, 0, len(ui.HandoffCandidates))
		for _, c := range ui.HandoffCandidates {
			if c == nil || c.DeviceId == "" {
				continue
			}
			name := byDeviceName[c.DeviceId]
			if text.IsEmpty(name) && c.DisplayName != "" {
				name = text.Plain(c.DisplayName)
			}
			if text.IsEmpty(name) {
				for _, d := range sorted {
					if d != nil && d.DeviceID == c.DeviceId {
						name = machine.ReadableClientNameText(d, sorted)
						break
					}
				}
			}
			if text.IsEmpty(name) {
				name = text.Msg(text.KeySecurityClient)
			}
			vm.Candidates = append(vm.Candidates, &corev1.HandoffCandidateItemView{
				DeviceId:    c.DeviceId,
				DisplayName: name,
			})
		}
	}

	if ui.HandoffConfirmTargetID != "" {
		targetName := text.Msg(text.KeySecurityClient)
		for _, c := range vm.Candidates {
			if c.DeviceId == ui.HandoffConfirmTargetID && !text.IsEmpty(c.DisplayName) {
				targetName = c.DisplayName
				break
			}
		}
		vm.ConfirmDialogBody = text.Msg(text.KeySecurityConfirmThatTheSuccessorDeviceSavedTheNewRecovery, text.ArgText("value", targetName))
	}
	return vm
}

// BuildExitConfirm builds Screen 55 (ExitConfirmView).
func BuildExitConfirm(ui *SecurityUIState) *corev1.ExitConfirmView {
	if ui == nil || ui.DeleteAccountBusy || ui.Exit.SkipClearSecurity || ui.Exit.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED {
		return &corev1.ExitConfirmView{
			Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_NONE,
			Step:   corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED,
		}
	}
	ex := ui.Exit
	busy := ex.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING || ex.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING
	title := text.Msg(text.KeySecurityExitAndDeleteLocalKeys)
	if ex.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_REJOIN_PAIRING {
		title = text.Msg(text.KeySecurityDeleteLocalKeysAndRejoin)
	}
	var confirmLabel *corev1.Text
	switch {
	case busy:
		confirmLabel = text.Msg(text.KeySecurityExiting)
	case ex.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED:
		confirmLabel = text.Msg(text.KeyCommonRetry)
	case ex.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_REJOIN_PAIRING:
		confirmLabel = text.Msg(text.KeySecurityRejoin)
	case ex.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT:
		confirmLabel = text.Msg(text.KeySecurityExit)
	default:
		confirmLabel = text.Msg(text.KeySecurityConfirmExit)
	}
	vm := &corev1.ExitConfirmView{
		Intent: ex.Intent, Step: ex.Step, Busy: busy,
		ShowDialog:   ex.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM || ex.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || ex.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED,
		CanConfirm:   ex.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM || ex.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED,
		CanDismiss:   ex.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING,
		Title:        title,
		ConfirmLabel: confirmLabel,
	}

	if ex.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING {
		vm.WarningBody = text.Msg(text.KeySecurityVerifyingManagementIdentityAndUnfinishedSecurityOperations)
		return vm
	}
	if !text.IsEmpty(ex.ErrorText) {
		vm.WarningBody = ex.ErrorText
		return vm
	}

	rejoinNote := ex.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_REJOIN_PAIRING
	switch ex.Risk {
	case ExitRiskUnfinishedJoin:
		vm.WarningBody = text.Msg(text.KeySecurityThisDeviceHasAnUnfinishedJoinRequestDeletingIt)
	case ExitRiskUnresolvedSecurityOp:
		vm.WarningBody = coalesceMsg(ex.AdviceMessage, text.Msg(text.KeySecurityTheSecurityOperationSOutcomeIsUnverifiedContinueThe))
	case ExitRiskOnlyManager:
		vm.WarningBody = coalesceMsg(ex.AdviceMessage, text.Msg(text.KeySecurityThisDeviceIsTheOnlyManagingClientTransferManagement))
	case ExitRiskCorruptForceReset:
		vm.WarningBody = text.Msg(text.KeySecurityTheLocalAccountUnfinishedRegistrationAndSecurityOperationsWill)
		rejoinNote = false
	default:
		if rejoinNote {
			vm.WarningBody = text.Msg(text.KeySecurityThisDeletesTheAccountKeysAndCacheOnThis)
			rejoinNote = false
		} else {
			vm.WarningBody = coalesceMsg(ex.AdviceMessage, text.Msg(text.KeySecurityExitingDeletesLocalKeysYouWillNeedToPair))
		}
	}
	if rejoinNote {
		vm.WarningBody = text.JoinLiteral("\n\n", vm.WarningBody, text.Msg(text.KeySecurityThisDeletesTheAccountKeysAndCacheOnThis))
	}
	return vm
}
