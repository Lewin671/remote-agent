package app

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/usage"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const (
	internalSecActionBase       uint64 = 1 << 60
	exitPushUnregisterTimerKey         = "exit-push-unregister"
	exitPushUnregisterTimeoutMs int64  = 3_000
)

type secPersistKind uint8

const (
	secPersistCreate secPersistKind = iota + 1
	secPersistRecovery
	secPersistHandoff
)

// Static init-time client configuration preserved across in-place account exit resets.
// Runtime state (locale, foreground, network) is read directly from the outgoing Model/Engine.
type clientInitConfig struct {
	platform               string
	deviceDescription      string
	inlineCrypto           bool
	defaultServer          string
	requestStoragePersist  bool
	exitPushUnregisterMode corev1.ExitPushUnregisterMode
}

type securityDirtyFlags struct {
	AppRoot         bool
	Onboarding      bool
	AddDevice       bool
	AccountSecurity bool
	Handoff         bool
	ExitConfirm     bool
}

func (d *securityDirtyFlags) markAll() {
	d.AppRoot, d.Onboarding, d.AddDevice, d.AccountSecurity, d.Handoff, d.ExitConfirm = true, true, true, true, true, true
}

var clearBanner screens.SecurityBannerState

func errBanner(t *corev1.Text) screens.SecurityBannerState {
	return screens.SecurityBannerState{Visible: true, Tone: corev1.SecurityBannerTone_SECURITY_BANNER_TONE_ERROR, Text: t}
}

func errBannerAct(t *corev1.Text, act corev1.SecurityBannerAction) screens.SecurityBannerState {
	return screens.SecurityBannerState{Visible: true, Tone: corev1.SecurityBannerTone_SECURITY_BANNER_TONE_ERROR, Text: t, Action: act}
}

func warnBanner(t *corev1.Text) screens.SecurityBannerState {
	return screens.SecurityBannerState{Visible: true, Tone: corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, Text: t}
}

// deliveryBanner says what holds up a device that was already let in. Trying again helps, unless the pairing itself is
// over: then only removing the unfinished pairing does.
func deliveryBanner(t *corev1.Text, meta security.WorkflowMeta) screens.SecurityBannerState {
	b := warnBanner(t)
	if meta.ErrReason != security.WorkflowReasonPairingCanceledRemoveCandidate && meta.ErrReason != security.WorkflowReasonPairingDeliveryExpiredRemoveCandidate {
		b.Action = corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY
	}
	return b
}

func infoBanner(t *corev1.Text) screens.SecurityBannerState {
	return screens.SecurityBannerState{Visible: true, Tone: corev1.SecurityBannerTone_SECURITY_BANNER_TONE_INFO, Text: t}
}

type secDoneFn func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect

type secPendingPersist struct {
	opID    uint64
	kind    secPersistKind
	server  string
	oldCode string
}

type parsedPairLink struct {
	code, server, raw string
	commit            []byte
}

type secControllerState struct {
	ui                      screens.SecurityUIState
	dirty                   securityDirtyFlags
	pendingActions          map[uint64]secDoneFn
	pendingPersists         map[uint64]*secPendingPersist
	secWriteOpID            uint64
	secRefreshOpID          uint64
	handoffWriteOpID        uint64
	handoffRefreshOpID      uint64
	addModalGen             uint64
	joinModalGen            uint64
	initialPair             *parsedPairLink
	refreshDevicesRequested bool
	lastRuntimeEmitted      bool
	lastRuntimeActive       bool
	lastRuntimeRemoved      bool
	lastRuntimeDeviceID     string
	lastRuntimeServer       string
}

func newSecControllerState() *secControllerState {
	return &secControllerState{
		ui: screens.SecurityUIState{
			Stage:                corev1.AppRootStage_APP_ROOT_STAGE_LOADING,
			Mode:                 corev1.OnboardingMode_ONBOARDING_MODE_ENTRY,
			JoinStep:             corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM,
			AddStep:              corev1.AddDeviceStep_ADD_DEVICE_STEP_IDLE,
			AddSelectedRemoveIDs: make(map[string]bool),
			SecSubpage:           corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW,
		},
		pendingActions:  make(map[uint64]secDoneFn),
		pendingPersists: make(map[uint64]*secPendingPersist),
	}
}

func (m *Model) ensureSec() *secControllerState {
	if m.sec == nil {
		m.sec = newSecControllerState()
	}
	return m.sec
}

func (c *Core) allocSecActionID() uint64 {
	if c.nextSecActionID < internalSecActionBase {
		c.nextSecActionID = internalSecActionBase
	}
	c.nextSecActionID++
	return c.nextSecActionID
}

func (c *Core) allocSecEffectOpID() uint64 {
	c.nextSecEffectOp++
	return c.nextSecEffectOp
}

func (c *Core) securityViewContext() screens.SecurityViewContext {
	w := c.m.sync.World()
	snap := c.m.sync.SecuritySnapshot()
	selfID := ""
	if sc := c.m.sec; sc != nil && sc.ui.Status != nil {
		selfID = sc.ui.Status.DeviceId
	}
	if selfID == "" {
		selfID = snap.SelfDeviceID
	}
	return screens.SecurityViewContext{
		NowMs:               c.m.sync.NowMs(),
		SyncLoaded:          snap.MachinesListed || snap.Loaded,
		SyncIsManager:       snap.IsManager,
		SyncLeaseEndMs:      snap.LeaseEndMs,
		SyncRecoveryPending: snap.RecoveryPending,
		SyncRecoveryReadyMs: snap.RecoveryReadyMs,
		SyncRecoveryStale:   snap.RecoveryStatusStale,
		Connecting:          w.DisplayGrace || w.ReachabilityUnknown,
		SelfDeviceID:        selfID,
		Devices:             snap.Devices,
		ManagerDisplay:      screens.ManagerNameText(w),
		MachineDisplayName:  c.m.sync.MachineDisplayName,
		IsDemo:              c.m.sync.IsDemoMode(),
		HeadIsPQ:            c.m.sync.SecurityEngine().HeadIsPQ(),
	}
}

func (c *Core) viewSecurity(screen *corev1.Screen) (*corev1.ViewModel, bool, error) {
	sc := c.m.ensureSec()
	switch screen.Screen.(type) {
	case *corev1.Screen_AppRoot:
		if !sc.ui.Initialized && c.m.sync.IsDemoMode() {
			return &corev1.ViewModel{View: &corev1.ViewModel_AppRoot{AppRoot: c.buildDemoAppRoot()}}, true, nil
		}
		return &corev1.ViewModel{View: &corev1.ViewModel_AppRoot{AppRoot: screens.BuildAppRoot(&sc.ui)}}, true, nil
	case *corev1.Screen_Onboarding:
		return &corev1.ViewModel{View: &corev1.ViewModel_Onboarding{Onboarding: screens.BuildOnboarding(&sc.ui)}}, true, nil
	case *corev1.Screen_AddDevice:
		return &corev1.ViewModel{View: &corev1.ViewModel_AddDevice{AddDevice: screens.BuildAddDevice(&sc.ui, c.securityViewContext())}}, true, nil
	case *corev1.Screen_AccountSecurity:
		return &corev1.ViewModel{View: &corev1.ViewModel_AccountSecurity{AccountSecurity: screens.BuildAccountSecurity(&sc.ui, c.securityViewContext())}}, true, nil
	case *corev1.Screen_Handoff:
		return &corev1.ViewModel{View: &corev1.ViewModel_Handoff{Handoff: screens.BuildHandoff(&sc.ui, c.securityViewContext())}}, true, nil
	case *corev1.Screen_ExitConfirm:
		return &corev1.ViewModel{View: &corev1.ViewModel_ExitConfirm{ExitConfirm: screens.BuildExitConfirm(&sc.ui)}}, true, nil
	default:
		return nil, false, nil
	}
}

// runSecOp dispatches a typed workflow request directly to the in-process security.Engine
// and invokes onDone when its WorkflowResult completes.
func (c *Core) runSecOp(ctx *sync.StepContext, req security.WorkflowRequest, onDone secDoneFn) uint64 {
	sc := c.m.ensureSec()
	req.ID = c.allocSecActionID()
	req.EmitEffect = false
	if onDone != nil {
		sc.pendingActions[req.ID] = onDone
	} else {
		sc.pendingActions[req.ID] = func(*sync.StepContext, *security.WorkflowResult, *corev1.Text) []*corev1.Effect { return nil }
	}
	effs := c.m.sync.SecurityEngine().RunWorkflow(c.m.sync.NowMs(), req, c.m.sync.SecurityDeviceOffers())
	c.m.sync.EmitSecurityEffects(ctx, effs)
	return req.ID
}

func syncSecBusy(sc *secControllerState) {
	sc.ui.SecBusy = sc.secWriteOpID != 0 || sc.secRefreshOpID != 0
}

func syncHandoffBusy(sc *secControllerState) {
	sc.ui.HandoffBusy = sc.handoffWriteOpID != 0 || sc.handoffRefreshOpID != 0
}

func (c *Core) runPanelOp(
	ctx *sync.StepContext,
	req security.WorkflowRequest,
	busy *bool,
	banner *screens.SecurityBannerState,
	dirty *bool,
	clearNotice **corev1.Text,
	onOK func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect,
) uint64 {
	*busy, *banner, *dirty = true, clearBanner, true
	if clearNotice != nil {
		*clearNotice = nil
	}
	return c.runSecOp(ctx, req, func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
		*busy, *dirty = false, true
		if !res.Ok {
			*banner = errBanner(errTxt)
			return nil
		}
		if onOK != nil {
			return onOK(ctx, res)
		}
		return nil
	})
}

// opErrText is what is said of a failed operation. One that only reads changes nothing, so losing the connection leaves
// no doubt about whether it went through.
func opErrText(res *security.WorkflowResult, errTxt *corev1.Text, isWrite bool) *corev1.Text {
	if res.Uncertain && !isWrite {
		return text.Msg(text.KeyConnectionNoServer)
	}
	return errTxt
}

func (c *Core) runAccountOp(ctx *sync.StepContext, req security.WorkflowRequest, isWrite bool, onOK func(ctx *sync.StepContext, res *security.WorkflowResult)) {
	sc := c.m.ensureSec()
	if isWrite || sc.secWriteOpID == 0 {
		sc.ui.SecErrorBanner = clearBanner
		sc.ui.SecSuccessNotice = nil
	}
	sc.dirty.AccountSecurity = true
	var opID uint64
	opID = c.runSecOp(ctx, req, func(cbCtx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
		sc.dirty.AccountSecurity = true
		if isWrite {
			if sc.secWriteOpID == opID {
				sc.secWriteOpID = 0
			}
		} else {
			if sc.secRefreshOpID == opID {
				sc.secRefreshOpID = 0
			}
		}
		syncSecBusy(sc)
		if !res.Ok {
			if isWrite || sc.secWriteOpID == 0 {
				sc.ui.SecErrorBanner = errBanner(opErrText(res, errTxt, isWrite))
			}
			return nil
		}
		if onOK != nil {
			onOK(cbCtx, res)
		}
		return nil
	})
	if isWrite {
		sc.secWriteOpID = opID
	} else {
		sc.secRefreshOpID = opID
	}
	syncSecBusy(sc)
}

func (c *Core) runHandoffOp(ctx *sync.StepContext, req security.WorkflowRequest, isWrite bool, onOK func(ctx *sync.StepContext, res *security.WorkflowResult)) {
	sc := c.m.ensureSec()
	if isWrite || sc.handoffWriteOpID == 0 {
		sc.ui.HandoffErrorBanner = clearBanner
		sc.ui.HandoffMessageBanner = nil
	}
	sc.dirty.Handoff = true
	var opID uint64
	opID = c.runSecOp(ctx, req, func(cbCtx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
		sc.dirty.Handoff = true
		if isWrite {
			if sc.handoffWriteOpID == opID {
				sc.handoffWriteOpID = 0
			}
		} else {
			if sc.handoffRefreshOpID == opID {
				sc.handoffRefreshOpID = 0
			}
		}
		syncHandoffBusy(sc)
		if !res.Ok {
			if isWrite || sc.handoffWriteOpID == 0 {
				sc.ui.HandoffErrorBanner = errBanner(opErrText(res, errTxt, isWrite))
			}
			return nil
		}
		if onOK != nil {
			onOK(cbCtx, res)
		}
		return nil
	})
	if isWrite {
		sc.handoffWriteOpID = opID
	} else {
		sc.handoffRefreshOpID = opID
	}
	syncHandoffBusy(sc)
}

func (c *Core) runRecOp(ctx *sync.StepContext, req security.WorkflowRequest, onOK func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect) {
	sc := c.m.ensureSec()
	c.runPanelOp(ctx, req, &sc.ui.RecBusy, &sc.ui.RecBanner, &sc.dirty.Onboarding, nil, onOK)
}

func (c *Core) runCreateOp(ctx *sync.StepContext, req security.WorkflowRequest, onOK func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect) {
	sc := c.m.ensureSec()
	c.runPanelOp(ctx, req, &sc.ui.CreateBusy, &sc.ui.CreateBanner, &sc.dirty.Onboarding, nil, onOK)
}

func isAdoptedReady(res *security.WorkflowResult) bool {
	return res.AccountAdopted != nil || (res.Status != nil && res.Status.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY)
}

func parsePairLinkStruct(raw string) *parsedPairLink {
	if code, srv, commit, ok := security.ParsePairLink(raw); ok {
		return &parsedPairLink{code: code, server: srv, raw: raw, commit: commit}
	}
	return nil
}

func applyParsedPairLink(ui *screens.SecurityUIState, p *parsedPairLink) {
	ui.JoinCodeDigits, ui.JoinCommitHint, ui.JoinRawLink = p.code, p.commit, p.raw
	if ui.JoinExistingRepair && ui.JoinExistingServer != "" {
		ui.JoinServerInput = ui.JoinExistingServer
	} else if !ui.JoinExistingRepair {
		ui.JoinServerInput = p.server
	}
}

func (c *Core) requestPersistEffect(kind secPersistKind, server, oldCode string) (uint64, []*corev1.Effect) {
	opID := c.allocSecEffectOpID()
	sc := c.m.ensureSec()
	if sc.pendingPersists == nil {
		sc.pendingPersists = make(map[uint64]*secPendingPersist)
	}
	sc.pendingPersists[opID] = &secPendingPersist{opID: opID, kind: kind, server: server, oldCode: oldCode}
	return opID, []*corev1.Effect{{Domain: &corev1.Effect_Security{Security: &corev1.SecurityEffect{Effect: &corev1.SecurityEffect_RequestStoragePersist{RequestStoragePersist: &corev1.RequestStoragePersistEffect{OpId: opID}}}}}}
}

// OnSecurityPollUpdate implements security.PollObserver.
func (c *Core) OnSecurityPollUpdate(u security.PollUpdate) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	switch u.Kind {
	case security.PollInitiatorJoined:
		if u.PairingID != "" && ui.AddPairingID != "" && u.PairingID != ui.AddPairingID {
			return
		}
		if u.Err != nil {
			if u.ErrCode == corev1.SecurityErrorCode_SECURITY_ERROR_CODE_FOREGROUND {
				return
			}
			errTxt := screens.SecurityWorkflowReasonText(u.Meta.ErrReason, u.Meta.ErrRaw)
			if !u.Retryable ||
				u.ErrCode == corev1.SecurityErrorCode_SECURITY_ERROR_CODE_CANCELED ||
				u.ErrCode == corev1.SecurityErrorCode_SECURITY_ERROR_CODE_NOT_FOUND {
				ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_FAILED
				ui.AddBanner = errBannerAct(errTxt, corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY)
			} else {
				ui.AddBanner = warnBanner(errTxt)
			}
			sc.dirty.AddDevice = true
			return
		}
		if u.Pairing != nil && u.Pairing.Joined && len(u.Pairing.SasEmoji) > 0 {
			c.applyInitiatorPairingInfo(u.Pairing)
			if ui.AddStep != corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS {
				ui.AddSASConfirmed = false
			}
			ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS
			ui.AddBanner = clearBanner
			sc.dirty.AddDevice = true
		}

	case security.PollInitiatorJoinerMeta:
		if u.PairingID != "" && ui.AddPairingID != "" && u.PairingID != ui.AddPairingID {
			return
		}
		if u.Pairing != nil {
			c.applyInitiatorPairingInfo(u.Pairing)
		}
		sc.dirty.AddDevice = true

	case security.PollInitiatorDelivery:
		if u.Err != nil {
			if ui.AddOpen && ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_DELIVERING {
				ui.AddBanner = deliveryBanner(screens.SecurityWorkflowReasonText(u.Meta.ErrReason, u.Meta.ErrRaw), u.Meta)
				sc.dirty.AddDevice = true
			}
			return
		}
		if u.Delivered {
			if ui.AddOpen && (ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_DELIVERING || ui.AddStep == corev1.AddDeviceStep_ADD_DEVICE_STEP_APPROVING) {
				ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_DONE
				ui.AddBusy = false
				ui.AddBanner = clearBanner
				if u.Pairing != nil && !text.IsEmpty(u.Pairing.RemoveOldNotice) {
					ui.AddRemoveOldWarning = u.Pairing.RemoveOldNotice
				}
				sc.dirty.AddDevice = true
			}
			sc.dirty.AccountSecurity = true
		}

	case security.PollRecoveryWindow:
		if u.Err != nil {
			ui.RecBanner = warnBanner(screens.SecurityWorkflowReasonText(u.Meta.ErrReason, u.Meta.ErrRaw))
			sc.dirty.Onboarding = true
			return
		}
		if u.Recovery != nil {
			if u.Recovery.ReadyMs > 0 {
				ui.RecReadyMs = u.Recovery.ReadyMs
			}
			ui.RecPhase = screens.DeriveRecoveryPhase(u.Recovery, nil)
			ui.RecBanner = clearBanner
			sc.dirty.Onboarding = true
		}
	}
}

// OnSecurityDevicesMayHaveChanged implements security.PollObserver.
func (c *Core) OnSecurityDevicesMayHaveChanged() {
	c.m.ensureSec().refreshDevicesRequested = true
}

func (c *Core) applyInitiatorPairingInfo(info *corev1.SecurityPairingInfo) {
	if info == nil {
		return
	}
	ui := &c.m.ensureSec().ui
	if info.PairingId != "" {
		ui.AddPairingID = info.PairingId
	}
	if info.Code != "" {
		ui.AddRawCode = info.Code
	}
	if info.Url != "" {
		ui.AddQRURL = info.Url
	}
	if info.ExpiresMs > 0 {
		ui.AddExpiresMs = info.ExpiresMs
	}
	if len(info.SasEmoji) > 0 {
		ui.AddSASEmoji = append([]string(nil), info.SasEmoji...)
	}
	if info.JoinerKind != v1.DeviceKind_DEVICE_KIND_UNSPECIFIED {
		ui.AddJoinerKind = info.JoinerKind
	}
	if !text.IsEmpty(info.ReplaceOldLabel) {
		ui.AddReplaceOldLabel = info.ReplaceOldLabel
	}
	if !text.IsEmpty(info.ReplaceOldHint) {
		ui.AddReplaceOldHint = info.ReplaceOldHint
	}
	if len(info.ReplacementCandidates) > 0 {
		ui.AddCandidates = info.ReplacementCandidates
		if !ui.AddUserToggledCandidates || ui.AddSelectedRemoveIDs == nil {
			ui.AddSelectedRemoveIDs = make(map[string]bool, len(info.ReplacementCandidates))
		}
		for _, cand := range info.ReplacementCandidates {
			if cand != nil && cand.DeviceId != "" {
				if _, exists := ui.AddSelectedRemoveIDs[cand.DeviceId]; !ui.AddUserToggledCandidates || !exists {
					ui.AddSelectedRemoveIDs[cand.DeviceId] = cand.DefaultSelected
				}
			}
		}
	}
	if !text.IsEmpty(info.RemoveOldNotice) {
		ui.AddRemoveOldWarning = info.RemoveOldNotice
	}
}

func (c *Core) dispatchSecurityUI(ctx *sync.StepContext, ev *corev1.SecurityEvent) ([]*corev1.Effect, bool) {
	if ev == nil {
		return nil, false
	}
	switch k := ev.GetEvent().(type) {
	case *corev1.SecurityEvent_ClientInit:
		return c.handleClientInit(ctx, k.ClientInit), true
	case *corev1.SecurityEvent_StoragePersistResult:
		return c.handleStoragePersistResult(ctx, k.StoragePersistResult), true
	case *corev1.SecurityEvent_PushUnregistered:
		return c.handlePushUnregistered(ctx, k.PushUnregistered), true
	case *corev1.SecurityEvent_AccountCachesCleared:
		return c.handleAccountCachesCleared(ctx, k.AccountCachesCleared), true
	case *corev1.SecurityEvent_ExternalLogout:
		return c.handleExternalLogout(ctx), true
	case *corev1.SecurityEvent_AppRootRetryBootstrap:
		return c.handleAppRootRetryBootstrap(ctx), true
	case *corev1.SecurityEvent_AppRootVerifyPendingOp:
		return c.handleAppRootVerifyPendingOp(ctx), true
	case *corev1.SecurityEvent_AppRootDismissUpgradeNotice:
		return c.handleAppRootDismissUpgradeNotice(ctx), true
	case *corev1.SecurityEvent_OnboardingSetMode:
		return c.handleOnboardingSetMode(ctx, k.OnboardingSetMode), true
	case *corev1.SecurityEvent_OnboardingCreateEdit:
		return c.handleOnboardingCreateEdit(k.OnboardingCreateEdit), true
	case *corev1.SecurityEvent_OnboardingCreateSubmit:
		return c.handleOnboardingCreateSubmit(ctx, k.OnboardingCreateSubmit), true
	case *corev1.SecurityEvent_OnboardingJoinEdit:
		return c.handleOnboardingJoinEdit(k.OnboardingJoinEdit), true
	case *corev1.SecurityEvent_OnboardingJoinSubmit:
		return c.handleOnboardingJoinSubmit(ctx, k.OnboardingJoinSubmit), true
	case *corev1.SecurityEvent_OnboardingJoinConfirmSas:
		return c.handleOnboardingJoinConfirmSAS(ctx), true
	case *corev1.SecurityEvent_OnboardingJoinCancel:
		return c.handleOnboardingJoinCancel(ctx), true
	case *corev1.SecurityEvent_OnboardingJoinBannerAction:
		return c.handleOnboardingJoinBannerAction(ctx), true
	case *corev1.SecurityEvent_OnboardingRecoveryEdit:
		return c.handleOnboardingRecoveryEdit(k.OnboardingRecoveryEdit), true
	case *corev1.SecurityEvent_OnboardingRecoveryAction:
		return c.handleOnboardingRecoveryAction(ctx, k.OnboardingRecoveryAction), true
	case *corev1.SecurityEvent_AddDeviceOpen:
		return c.handleAddDeviceOpen(ctx, k.AddDeviceOpen), true
	case *corev1.SecurityEvent_AddDeviceClose:
		return c.handleAddDeviceClose(ctx, k.AddDeviceClose), true
	case *corev1.SecurityEvent_AddDeviceAction:
		return c.handleAddDeviceAction(ctx, k.AddDeviceAction), true
	case *corev1.SecurityEvent_AccountSecurityOpen:
		return c.handleAccountSecurityOpen(ctx, k.AccountSecurityOpen), true
	case *corev1.SecurityEvent_AccountSecurityClose:
		return c.handleAccountSecurityClose(), true
	case *corev1.SecurityEvent_AccountSecurityAction:
		return c.handleAccountSecurityAction(ctx, k.AccountSecurityAction), true
	case *corev1.SecurityEvent_HandoffAction:
		return c.handleHandoffAction(ctx, k.HandoffAction), true
	case *corev1.SecurityEvent_ExitRequest:
		return c.handleExitRequest(ctx, k.ExitRequest), true
	case *corev1.SecurityEvent_ExitConfirm:
		return c.handleExitConfirm(ctx, k.ExitConfirm), true
	case *corev1.SecurityEvent_DeleteAccount:
		return c.handleDeleteAccount(ctx, k.DeleteAccount), true
	default:
		return nil, false
	}
}

// ---- Bootstrap & AppRoot Handlers ----

func (c *Core) handleClientInit(ctx *sync.StepContext, ev *corev1.ClientInitEvent) []*corev1.Effect {
	if ev == nil {
		return nil
	}
	c.clientCfg = &clientInitConfig{
		platform:               ev.Platform,
		deviceDescription:      ev.DeviceDescription,
		inlineCrypto:           ev.InlineCrypto,
		defaultServer:          strings.TrimSpace(ev.DefaultServer),
		requestStoragePersist:  ev.RequestStoragePersist,
		exitPushUnregisterMode: ev.ExitPushUnregisterMode,
	}
	c.applyRuntimeConfigToModel(
		usage.NormalizeUILocale(ev.UiLocale),
		ev.Foreground,
		ev.NetworkAvailable,
		ev.NetworkSignature,
	)
	if ev.Theme != corev1.ThemePreference_THEME_PREFERENCE_UNSPECIFIED || ev.Palette != corev1.PalettePreference_PALETTE_PREFERENCE_UNSPECIFIED {
		extra := c.m.ensureSettings()
		if ev.Theme != corev1.ThemePreference_THEME_PREFERENCE_UNSPECIFIED && extra.Theme != ev.Theme {
			extra.Theme = ev.Theme
			c.m.settingsDirty.Settings = true
		}
		if ev.Palette != corev1.PalettePreference_PALETTE_PREFERENCE_UNSPECIFIED {
			resolved := screens.NormalizePalettePreference(ev.Palette)
			if extra.Palette != resolved {
				extra.Palette = resolved
				c.m.settingsDirty.Settings = true
			}
		}
	}

	sc := c.m.ensureSec()
	defSrv := c.clientCfg.defaultServer
	sc.ui.Initialized = true
	sc.ui.EntryDefaultServer, sc.ui.CreateServerInput, sc.ui.JoinServerInput, sc.ui.RecServerInput = defSrv, defSrv, defSrv, defSrv
	sc.ui.Stage, sc.ui.BootstrapErrText = corev1.AppRootStage_APP_ROOT_STAGE_LOADING, nil

	sc.initialPair = nil
	if ev.InitialUrl != "" {
		sc.initialPair = parsePairLinkStruct(ev.InitialUrl)
	}

	c.runBootstrap(ctx)
	sc.dirty.markAll()
	return nil
}

func (c *Core) applyRuntimeConfigToModel(uiLocale string, foreground, networkAvailable bool, networkSignature string) {
	c.m.state.UILocale = usage.NormalizeUILocale(uiLocale)
	c.m.sync.SetInitialNetworkState(networkAvailable, networkSignature)
	secEng := c.m.sync.SecurityEngine()
	if cfg := c.clientCfg; cfg != nil {
		c.m.sync.SetPlatformIdentity(cfg.platform, cfg.deviceDescription)
		secEng.Configure(&corev1.SecurityConfigEvent{
			InlineCrypto:      cfg.inlineCrypto,
			Foreground:        foreground,
			Platform:          cfg.platform,
			DeviceDescription: cfg.deviceDescription,
		})
		c.m.ensureSec().ui.EntryDefaultServer = cfg.defaultServer
	} else {
		secEng.SetForeground(foreground)
	}
}

func (c *Core) runBootstrap(ctx *sync.StepContext) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowBootstrap},
		func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			sc.dirty.AppRoot, sc.dirty.Onboarding = true, true
			if !res.Ok {
				ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_BOOTSTRAP_ERROR
				ui.BootstrapErrText = bootstrapErrorText(errTxt)
				ui.BootstrapCanRetry = true
				ui.BootstrapCanReset = res.ErrorCode != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_STORAGE
				return nil
			}
			st := res.Status
			if st == nil {
				ui.Stage, ui.Mode = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING, corev1.OnboardingMode_ONBOARDING_MODE_ENTRY
				return nil
			}
			switch st.Bootstrap {
			case corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY:
				return c.enterReadyAccount(ctx, st, nil)
			case corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_REMOVED:
				ui.Stage, ui.RemovalVerified = corev1.AppRootStage_APP_ROOT_STAGE_REMOVED, true
				var out []*corev1.Effect
				c.emitRuntimeChangedIfNeeded(&out, false, true, st.Server, st.DeviceId, st.AccountId, false)
				return out
			case corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_CLOCK_SKEWED:
				ui.Stage, ui.BootstrapCanRetry, ui.BootstrapCanReset = corev1.AppRootStage_APP_ROOT_STAGE_BOOTSTRAP_ERROR, true, false
				ui.BootstrapErrText = text.Msg(text.KeyErrorsThisDeviceSClockIsBehindTheAccountState)
			case corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_INVALID:
				ui.Stage, ui.BootstrapCanRetry, ui.BootstrapCanReset = corev1.AppRootStage_APP_ROOT_STAGE_BOOTSTRAP_ERROR, true, true
				ui.BootstrapErrText = bootstrapErrorText(st.ErrorText)
			case corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_CREATE:
				ui.Stage, ui.Mode = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING, corev1.OnboardingMode_ONBOARDING_MODE_CREATE
				if st.Server != "" {
					ui.CreateServerInput = st.Server
				}
			case corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_RECOVERY:
				ui.Stage, ui.Mode = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING, corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY
				if st.Server != "" {
					ui.RecServerInput = st.Server
				}
				if st.PendingOp != nil && st.PendingOp.RecoveryId != "" {
					c.runRecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowResumeRecovery},
						func(ctx *sync.StepContext, res *security.WorkflowResult) []*corev1.Effect {
							c.syncRecoveryPhase(ctx, res)
							return nil
						})
				}
			case corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_REGISTRATION:
				ui.Stage, ui.Mode = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING, corev1.OnboardingMode_ONBOARDING_MODE_JOIN
				ui.JoinPendingRegistration, ui.JoinStep = true, corev1.JoinPairingStep_JOIN_PAIRING_STEP_WORKING
				if st.Server != "" {
					ui.JoinServerInput = st.Server
				}
				c.resumePendingRegistration(ctx)
			default: // EMPTY
				if st.DeviceId != "" && st.Server != "" {
					srv := st.Server
					ui.RetainedServer = srv
					c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowCheckRetainedDenied},
						func(ctx *sync.StepContext, r *security.WorkflowResult, _ *corev1.Text) []*corev1.Effect {
							sc.dirty.AppRoot, sc.dirty.Onboarding = true, true
							if r.Ok && r.Flag {
								ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_RETAINED_DENIED
								return nil
							}
							c.landInEmptyOnboarding(ctx, true, srv)
							return nil
						})
					return nil
				}
				c.landInEmptyOnboarding(ctx, false, "")
			}
			return nil
		})
}

// bootstrapErrorText is what the page of a failed start says. Without a key the reason is the store's own
// diagnostic ("storage", "vault_status_-25300"), which tells the person holding the device nothing.
func bootstrapErrorText(reason *corev1.Text) *corev1.Text {
	if reason.GetKey() == "" {
		return text.Msg(text.KeyErrorsThisDeviceSSecurityStateCouldNotBeVerified)
	}
	return reason
}

func (c *Core) joinErrorBanner(res *security.WorkflowResult, errTxt *corev1.Text) screens.SecurityBannerState {
	return screens.BuildJoinBannerState(errTxt, res.ErrorCode, res.Meta.ErrReason, res.Retryable, res.Uncertain, res.ErrorAction)
}

func (c *Core) resumePendingRegistration(ctx *sync.StepContext) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	ui.JoinBusy, ui.JoinStep = true, corev1.JoinPairingStep_JOIN_PAIRING_STEP_WORKING
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowResumePendingOp},
		func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			ui.JoinBusy, sc.dirty.AppRoot, sc.dirty.Onboarding = false, true, true
			if res.Ok && res.Status != nil {
				if res.Status.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY {
					return c.enterReadyAccount(ctx, res.Status, res.AccountAdopted)
				}
				if res.Status.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_EMPTY {
					ui.JoinPendingRegistration, ui.JoinStep, ui.Mode = false, corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM, corev1.OnboardingMode_ONBOARDING_MODE_ENTRY
					return nil
				}
			}
			ui.JoinBanner = c.joinErrorBanner(res, errTxt)
			return nil
		})
}

func (c *Core) handleAppRootRetryBootstrap(ctx *sync.StepContext) []*corev1.Effect {
	sc := c.m.ensureSec()
	sc.ui.Stage, sc.ui.BootstrapErrText, sc.dirty.AppRoot = corev1.AppRootStage_APP_ROOT_STAGE_LOADING, nil, true
	c.runBootstrap(ctx)
	return nil
}

func (c *Core) handleAppRootVerifyPendingOp(ctx *sync.StepContext) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.RemovedVerifyBusy {
		return nil
	}
	ui.RemovedVerifyBusy, ui.RemovedVerifyResultText, sc.dirty.AppRoot = true, nil, true
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowResumePendingOp},
		func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			ui.RemovedVerifyBusy, sc.dirty.AppRoot = false, true
			if !res.Ok {
				ui.RemovedVerifyResultText = errTxt
				return nil
			}
			if res.Status != nil && res.Status.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY {
				return c.enterReadyAccount(ctx, res.Status, res.AccountAdopted)
			}
			if res.Status != nil && res.Status.PendingOp != nil {
				ui.RemovedVerifyResultText = text.Msg(text.KeySettingsTheOriginalOperationIsUnfinishedContinueVerifying)
			} else {
				ui.RemovedVerifyResultText = text.Msg(text.KeySettingsTheOriginalSecurityOperationIsVerifiedCompleteYouCan)
			}
			return nil
		})
	return nil
}

func (c *Core) handleAppRootDismissUpgradeNotice(ctx *sync.StepContext) []*corev1.Effect {
	sc := c.m.ensureSec()
	if sc.ui.Status != nil {
		sc.ui.Status.LegacyRepairNotice = false
	}
	sc.dirty.AppRoot, sc.dirty.Onboarding = true, true
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowDismissUpgradeNotice}, func(*sync.StepContext, *security.WorkflowResult, *corev1.Text) []*corev1.Effect {
		sc.dirty.AppRoot, sc.dirty.Onboarding = true, true
		return nil
	})
	return []*corev1.Effect{{Domain: &corev1.Effect_Security{Security: &corev1.SecurityEffect{Effect: &corev1.SecurityEffect_DismissUpgradeNotice{DismissUpgradeNotice: &corev1.DismissUpgradeNoticeEffect{}}}}}}
}

func (c *Core) handleStoragePersistResult(ctx *sync.StepContext, ev *corev1.StoragePersistResultEvent) []*corev1.Effect {
	sc := c.m.ensureSec()
	if ev == nil || sc.pendingPersists == nil {
		return nil
	}
	pp, ok := sc.pendingPersists[ev.OpId]
	if !ok || pp == nil {
		return nil
	}
	delete(sc.pendingPersists, ev.OpId)
	switch pp.kind {
	case secPersistCreate:
		sc.ui.CreateHasPersist, sc.ui.CreateStoragePersisted = true, ev.Persisted
		c.prepareCreationOp(ctx, pp.server, ev.Persisted)
		sc.dirty.Onboarding = true
	case secPersistRecovery:
		sc.ui.RecHasPersist, sc.ui.RecStoragePersisted = true, ev.Persisted
		c.prepareRecoveryOp(ctx, pp.server, pp.oldCode)
		sc.dirty.Onboarding = true
	case secPersistHandoff:
		sc.ui.HandoffHasPersist, sc.ui.HandoffStoragePersisted = true, ev.Persisted
		if sc.handoffWriteOpID == pp.opID {
			sc.handoffWriteOpID = 0
		}
		c.prepareHandoffCodeOp(ctx, ev.Persisted)
		sc.dirty.Handoff = true
	}
	return nil
}
