package app

import (
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/usage"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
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

// ---- Exit Flow (Two-Phase Storage Re-Read Risk Check + Push Unregister + In-Place Reset) ----

func (c *Core) classifyExitRisk(advice *security.ExitAdvice, status *corev1.SecurityWorkflowStatus, checkFailed bool, intent corev1.ExitIntentKind) screens.ExitRisk {
	if checkFailed && intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_SETUP_RESET {
		return screens.ExitRiskCorruptForceReset
	}
	if status != nil && status.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_REGISTRATION {
		return screens.ExitRiskUnfinishedJoin
	}
	if advice != nil {
		if advice.Unresolved {
			return screens.ExitRiskUnresolvedSecurityOp
		}
		if advice.Authority {
			return screens.ExitRiskOnlyManager
		}
	}
	return screens.ExitRiskOrdinaryMember
}

func (c *Core) handleExitRequest(ctx *sync.StepContext, act *corev1.ExitRequestAction) []*corev1.Effect {
	if act == nil || act.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_NONE {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.DeleteAccountBusy || ui.Exit.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING || ui.Exit.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING {
		return nil
	}
	srv := strings.TrimSpace(act.Server)
	if srv == "" {
		srv = c.m.sync.SecurityEngine().EffectiveServer()
	}
	if srv == "" && ui.Status != nil {
		srv = ui.Status.Server
	}
	if srv == "" {
		srv = ui.RetainedServer
	}
	ui.Exit = screens.SecurityExitState{
		Intent:         act.Intent,
		Step:           corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING,
		Server:         srv,
		PreserveServer: srv,
	}
	sc.dirty.ExitConfirm = true
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowCheckExitAdvice},
		func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			if ui.DeleteAccountBusy || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING {
				return nil
			}
			sc.dirty.ExitConfirm = true
			if !res.Ok && ui.Exit.Intent != corev1.ExitIntentKind_EXIT_INTENT_KIND_SETUP_RESET {
				ui.Exit.Step, ui.Exit.ErrorText = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED, errTxt
				return nil
			}
			risk := c.classifyExitRisk(res.ExitAdvice, ui.Status, !res.Ok, ui.Exit.Intent)
			ui.Exit.Risk = risk
			if res.ExitAdvice != nil {
				ui.Exit.AdviceMessage = res.ExitAdvice.MessageText
			}
			if ui.Exit.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_REJOIN_PAIRING && risk == screens.ExitRiskOrdinaryMember {
				return c.beginExitExecution(ctx)
			}
			ui.Exit.Step = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM
			return nil
		})
	return nil
}

func (c *Core) handleExitConfirm(ctx *sync.StepContext, act *corev1.ExitConfirmAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.DeleteAccountBusy {
		return nil
	}
	if !act.Confirm {
		if ui.Exit.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING {
			return nil
		}
		if ui.Exit.SecurityCleared {
			return c.executeInPlaceExitReset(ctx, ui.Exit.Intent, ui.Exit.PreserveServer)
		}
		ui.Exit = screens.SecurityExitState{Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED}
		sc.dirty.ExitConfirm = true
		return nil
	}
	fromStep := ui.Exit.Step
	if fromStep != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM &&
		fromStep != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED {
		return nil
	}
	if ui.Exit.SecurityCleared {
		ui.Exit.Step, ui.Exit.ErrorText, sc.dirty.ExitConfirm = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING, nil, true
		return c.emitExitClearAccountCaches()
	}
	if ui.Exit.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_SETUP_RESET {
		if fromStep == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED && !ui.Exit.Confirmed {
			ui.Exit.ErrorText, ui.Exit.Step, sc.dirty.ExitConfirm = nil, corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM, true
			return nil
		}
		return c.beginExitExecution(ctx)
	}
	ui.Exit.Step, ui.Exit.ErrorText, sc.dirty.ExitConfirm = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING, nil, true
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowCheckExitAdvice},
		func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			if ui.DeleteAccountBusy || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING {
				return nil
			}
			sc.dirty.ExitConfirm = true
			if !res.Ok {
				ui.Exit.Step, ui.Exit.ErrorText = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED, errTxt
				return nil
			}
			nextRisk := c.classifyExitRisk(res.ExitAdvice, ui.Status, false, ui.Exit.Intent)
			if res.ExitAdvice != nil {
				ui.Exit.AdviceMessage = res.ExitAdvice.MessageText
			}
			if (fromStep == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED && !ui.Exit.Confirmed) || nextRisk != ui.Exit.Risk {
				ui.Exit.Risk, ui.Exit.Confirmed, ui.Exit.Step = nextRisk, false, corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM
				return nil
			}
			return c.beginExitExecution(ctx)
		})
	return nil
}

func unregisterPushEffect(opID uint64) []*corev1.Effect {
	return []*corev1.Effect{{
		Domain: &corev1.Effect_Security{Security: &corev1.SecurityEffect{Effect: &corev1.SecurityEffect_UnregisterPushOnExit{
			UnregisterPushOnExit: &corev1.UnregisterPushOnExitEffect{
				OpId: opID,
			},
		}}},
	}}
}

func (c *Core) exitPushUnregisterMode() corev1.ExitPushUnregisterMode {
	if c.clientCfg == nil {
		return corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_LOCAL_ONLY
	}
	return c.clientCfg.exitPushUnregisterMode
}

func (c *Core) exitPushNeedsRelayRPC() bool {
	mode := c.exitPushUnregisterMode()
	return mode == corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_WEB_PUSH ||
		mode == corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_FCM
}

func (c *Core) emitExitPushRelayRPC(ctx *sync.StepContext, srv, tok string) {
	if tok == "" {
		return
	}
	ui := &c.m.ensureSec().ui
	switch c.exitPushUnregisterMode() {
	case corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_WEB_PUSH:
		reqBytes, _ := proto.Marshal(&v1.SetPushSubscriptionRequest{})
		ui.Exit.PushRpcOpID = c.m.sync.StartExitPushUnregister(
			ctx, srv, tok,
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_SUBSCRIPTION,
			reqBytes,
			exitPushUnregisterTimeoutMs,
		)
	case corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_FCM:
		reqBytes, _ := proto.Marshal(&v1.SetPushTargetRequest{Type: v1.PushType_PUSH_TYPE_FCM})
		ui.Exit.PushRpcOpID = c.m.sync.StartExitPushUnregister(
			ctx, srv, tok,
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_TARGET,
			reqBytes,
			exitPushUnregisterTimeoutMs,
		)
	}
}

func (c *Core) beginExitExecution(ctx *sync.StepContext) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	ui.Exit.Confirmed, ui.Exit.Step, ui.Exit.ErrorText, sc.dirty.ExitConfirm = true, corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING, nil, true
	c.m.sync.SetDeviceMetaUpdatesPaused(true)

	srv := ui.Exit.Server
	if srv == "" {
		srv = c.m.sync.SecurityEngine().EffectiveServer()
	}
	if srv != "" {
		pushOpID := c.allocSecEffectOpID()
		ui.Exit.PushOpID = pushOpID
		ui.Exit.PushRpcOpID = 0
		ui.Exit.PushSyncOpID = 0
		c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, exitPushUnregisterTimerKey, exitPushUnregisterTimeoutMs)
		if c.exitPushNeedsRelayRPC() {
			tok := c.m.sync.SecurityEngine().CachedAuthToken()
			if tok == "" && ui.Status != nil && ui.Status.DeviceId != "" {
				ui.Exit.PushSyncOpID = pushOpID
				c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowSyncNow},
					func(cbCtx *sync.StepContext, _ *security.WorkflowResult, _ *corev1.Text) []*corev1.Effect {
						if ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || ui.Exit.PushSyncOpID != pushOpID {
							return nil
						}
						ui.Exit.PushSyncOpID = 0
						c.emitExitPushRelayRPC(cbCtx, srv, c.m.sync.SecurityEngine().CachedAuthToken())
						c.maybeFinishExitPushUnregister(cbCtx)
						return nil
					})
			} else {
				c.emitExitPushRelayRPC(ctx, srv, tok)
			}
		}
		// Always emit local push unregistration immediately so offline SyncNow
		// timeouts never leave local browser/FCM push subscriptions registered.
		return unregisterPushEffect(pushOpID)
	}
	c.proceedExitClearSecurity(ctx)
	return nil
}

func (c *Core) maybeFinishExitPushUnregister(ctx *sync.StepContext) {
	ui := &c.m.ensureSec().ui
	if ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING {
		return
	}
	if ui.Exit.PushOpID != 0 || ui.Exit.PushRpcOpID != 0 || ui.Exit.PushSyncOpID != 0 {
		return
	}
	c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, exitPushUnregisterTimerKey)
	if ui.Exit.SkipClearSecurity {
		if ui.Exit.CacheOpID == 0 {
			ctx.Raw = append(ctx.Raw, c.executeInPlaceExitReset(ctx, ui.Exit.Intent, ui.Exit.PreserveServer)...)
		}
		return
	}
	c.proceedExitClearSecurity(ctx)
}

func (c *Core) handlePushUnregistered(ctx *sync.StepContext, ev *corev1.PushUnregisteredEvent) []*corev1.Effect {
	ui := &c.m.ensureSec().ui
	if ev == nil || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || ui.Exit.PushOpID == 0 || ui.Exit.PushOpID != ev.OpId {
		return nil
	}
	ui.Exit.PushOpID = 0
	c.maybeFinishExitPushUnregister(ctx)
	return nil
}

func (c *Core) handleExitPushRpcDone(ctx *sync.StepContext, opID uint64) {
	ui := &c.m.ensureSec().ui
	if opID == 0 || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || ui.Exit.PushRpcOpID == 0 || ui.Exit.PushRpcOpID != opID {
		return
	}
	ui.Exit.PushRpcOpID = 0
	c.maybeFinishExitPushUnregister(ctx)
}

func (c *Core) handleExitPushUnregisterTimeout(ctx *sync.StepContext) []*corev1.Effect {
	ui := &c.m.ensureSec().ui
	if ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || (ui.Exit.PushOpID == 0 && ui.Exit.PushRpcOpID == 0 && ui.Exit.PushSyncOpID == 0) {
		return nil
	}
	if ui.Exit.PushRpcOpID != 0 {
		c.m.sync.CancelExitPushUnregister(ctx, ui.Exit.PushRpcOpID)
		ui.Exit.PushRpcOpID = 0
	}
	ui.Exit.PushOpID = 0
	ui.Exit.PushSyncOpID = 0
	if ui.Exit.SkipClearSecurity {
		if ui.Exit.CacheOpID == 0 {
			return c.executeInPlaceExitReset(ctx, ui.Exit.Intent, ui.Exit.PreserveServer)
		}
		return nil
	}
	c.proceedExitClearSecurity(ctx)
	return nil
}

func (c *Core) emitExitClearAccountCaches() []*corev1.Effect {
	ui := &c.m.ensureSec().ui
	cacheOpID := c.allocSecEffectOpID()
	ui.Exit.CacheOpID = cacheOpID
	var out []*corev1.Effect
	if ui.Exit.PreserveServer != "" {
		out = append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_PersistLastServer{PersistLastServer: &corev1.PersistLastServerEffect{Server: ui.Exit.PreserveServer}}}))
	}
	return append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_ClearAccountCaches{ClearAccountCaches: &corev1.ClearAccountCachesEffect{OpId: cacheOpID, PreserveServer: ui.Exit.PreserveServer}}}))
}

func (c *Core) proceedExitClearSecurity(ctx *sync.StepContext) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	c.m.sync.InvalidateAccountAuthForExit(ctx)
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowClearSecurity},
		func(_ *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			sc.dirty.ExitConfirm = true
			if !res.Ok {
				c.m.sync.ResumeAccountAuthAfterFailedExit()
				ui.Exit.Step, ui.Exit.ErrorText = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED, errTxt
				return nil
			}
			ui.Exit.SecurityCleared = true
			return c.emitExitClearAccountCaches()
		})
}

func (c *Core) handleDeleteAccount(ctx *sync.StepContext, act *corev1.DeleteAccountAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if act.ClearError {
		if !ui.DeleteAccountBusy && ui.DeleteAccountError != nil {
			ui.DeleteAccountError = nil
			sc.dirty.AccountSecurity = true
		}
		return nil
	}
	if c.isExitOrDeleteInProgress() || ui.SecBusy || ui.HandoffBusy || ui.AddBusy {
		return nil
	}
	if extra := c.m.settings; extra != nil && (extra.DeviceAction.IsBusy() || extra.RenameSaving) {
		return nil
	}
	if c.m.sync.IsDemoMode() {
		ui.DeleteAccountError = text.Msg(text.KeyErrorsThisDeviceSSecurityStateCouldNotBeVerified)
		sc.dirty.AccountSecurity = true
		return nil
	}
	if ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED {
		ui.Exit = screens.SecurityExitState{Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED}
		sc.dirty.ExitConfirm = true
	}
	srv := c.m.sync.SecurityEngine().EffectiveServer()
	if srv == "" && ui.Status != nil {
		srv = ui.Status.Server
	}
	ui.DeleteAccountBusy = true
	ui.DeleteAccountError = nil
	c.m.sync.SetDeviceMetaUpdatesPaused(true)
	sc.dirty.AccountSecurity = true
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowDeleteAccount},
		func(cbCtx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			sc.dirty.AccountSecurity = true
			if !res.Ok {
				ui.DeleteAccountBusy = false
				ui.DeleteAccountError = errTxt
				c.m.sync.SetDeviceMetaUpdatesPaused(false)
				return nil
			}
			// WorkflowDeleteAccount has already deleted the relay account and cleared local
			// security storage; stop sync, live streams, timers, and machine polls FIRST so
			// nothing can write back old-account caches during the push-unregister window,
			// then emit ClearAccountCachesEffect in parallel with local push unregistration.
			// Both must settle before executeInPlaceExitReset runs.
			c.stopConnCheck(cbCtx, true)
			pollCancels := c.cancelActiveMachinePolls()
			c.m.sync.StopAllForLogout(cbCtx)
			c.m.visibleSessionStack = nil
			c.m.visibleSessionID = ""
			ui.Exit = screens.SecurityExitState{
				Intent:            corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT,
				Step:              corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING,
				Server:            srv,
				PreserveServer:    srv,
				SkipClearSecurity: true,
			}
			out := make([]*corev1.Effect, 0, len(pollCancels)+3)
			out = append(out, pollCancels...)
			out = append(out, c.emitExitClearAccountCaches()...)
			if srv != "" {
				pushOpID := c.allocSecEffectOpID()
				ui.Exit.PushOpID = pushOpID
				c.m.sync.ScheduleAppTimer(cbCtx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, exitPushUnregisterTimerKey, exitPushUnregisterTimeoutMs)
				out = append(out, unregisterPushEffect(pushOpID)...)
			}
			return out
		})
	return nil
}

func (c *Core) handleAccountCachesCleared(ctx *sync.StepContext, ev *corev1.AccountCachesClearedEvent) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ev == nil || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || ui.Exit.CacheOpID == 0 || ui.Exit.CacheOpID != ev.OpId {
		return nil
	}
	ui.Exit.CacheOpID = 0
	// On the DeleteAccount path (SkipClearSecurity=true), the server account is already
	// permanently deleted and local security keys are already cleared, so retrying local
	// cache cleanup has no recovery value; intentionally proceed with in-place reset even
	// when ev.Error is non-empty.
	if ev.Error != "" && !ui.Exit.SkipClearSecurity {
		ui.Exit.Step, ui.Exit.ErrorText, sc.dirty.ExitConfirm = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED, text.Msg(text.KeyErrorsCommandFailed), true
		return nil
	}
	if ui.Exit.SkipClearSecurity && (ui.Exit.PushOpID != 0 || ui.Exit.PushRpcOpID != 0 || ui.Exit.PushSyncOpID != 0) {
		return nil
	}
	return c.executeInPlaceExitReset(ctx, ui.Exit.Intent, ui.Exit.PreserveServer)
}

func (c *Core) handleExternalLogout(ctx *sync.StepContext) []*corev1.Effect {
	return c.executeInPlaceExitReset(ctx, corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT, "")
}

// executeInPlaceExitReset stops sync, cancels every active timer/stream/direct route,
// discards the old Model completely while preserving monotonic op_id counters, and
// re-initializes Core in place into ONBOARDING with non-account client config preserved.
func (c *Core) executeInPlaceExitReset(ctx *sync.StepContext, intent corev1.ExitIntentKind, preserveServer string) []*corev1.Effect {
	c.stopConnCheck(ctx, true)
	pollCancels := c.cancelActiveMachinePolls()
	c.m.sync.StopAllForLogout(ctx)
	stopEffects := make([]*corev1.Effect, 0, len(ctx.Raw)+len(pollCancels))
	stopEffects = append(stopEffects, ctx.Raw...)
	stopEffects = append(stopEffects, pollCancels...)
	ctx.Raw = nil
	ctx.Settled = nil

	nowMs := c.m.sync.NowMs()
	monoMs := c.m.sync.MonoMs()
	cal := c.m.sync.Calendar()
	uiLocale := c.m.state.UILocale
	fg := c.m.sync.SecurityEngine().IsForeground()
	netAvail, netSig := c.m.sync.NetworkState()
	c.nextSyncOpSeq = max(c.nextSyncOpSeq, c.m.sync.NextOpSeq())
	c.nextRelayOpSeq = max(c.nextRelayOpSeq, c.m.sync.NextRelayOpSeq())
	c.nextLegSeq = max(c.nextLegSeq, c.m.sync.NextLegSeq())
	c.nextSecOpID = max(c.nextSecOpID, c.m.sync.SecurityEngine().NextOpID())
	c.nextTimerSeq = max(c.nextTimerSeq, c.m.sync.NextTimerSeq())
	c.nextDirectSendSeq = max(c.nextDirectSendSeq, c.m.sync.NextDirectSendSeq())
	tc := c.m.sync.TransportCounters()
	c.nextPCID = max(c.nextPCID, tc.NextPCID)
	c.nextTransportAgreeOp = max(c.nextTransportAgreeOp, tc.NextAgreeOp)
	c.nextTransportSignOp = max(c.nextTransportSignOp, tc.NextSignOp)
	c.nextTicketID = max(c.nextTicketID, tc.NextTicketID)
	c.nextTransportRound = max(c.nextTransportRound, tc.NextRound)
	c.nextScheduleCacheOpID = max(c.nextScheduleCacheOpID, c.m.nextScheduleCacheOpID)
	if c.m.attachments != nil {
		c.nextAttOpID = max(c.nextAttOpID, c.m.attachments.nextOpID)
	}
	if c.m.sharedFiles != nil {
		c.nextSFOpID = max(c.nextSFOpID, c.m.sharedFiles.nextOpID)
	}
	if c.m.settings != nil {
		c.nextPushApplyOpID = max(c.nextPushApplyOpID, c.m.settings.NextPushApplyOpID)
		c.nextDirectPrefOpID = max(c.nextDirectPrefOpID, c.m.settings.NextDirectPrefOpID)
	}

	c.initModel()
	if nowMs > 0 || monoMs > 0 {
		months := make([]*corev1.MonthStart, 0, len(cal.Months))
		for _, m := range cal.Months {
			months = append(months, &corev1.MonthStart{Year: m.Year, Month: m.Month, StartMs: m.StartMs})
		}
		tzAtMs := make([]int64, len(cal.TZTransitions))
		tzOffsets := make([]int32, len(cal.TZTransitions))
		for i, tr := range cal.TZTransitions {
			tzAtMs[i], tzOffsets[i] = tr.AtMs, tr.OffsetMinutes
		}
		c.m.sync.HandleEvent(&corev1.Event{
			NowMs:  nowMs,
			MonoMs: monoMs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
				ClockUpdated: &corev1.LocalCalendar{
					NowMs:                     nowMs,
					TodayStartMs:              cal.TodayStartMs,
					YesterdayStartMs:          cal.YesterdayStartMs,
					WeekStartMs:               cal.WeekStartMs,
					NowYear:                   int32(cal.NowYear),
					Months:                    months,
					Timezone:                  cal.Timezone,
					TzOffsetMinutes:           cal.UTCOffsetMinutes,
					HasTzOffset:               cal.HasUTCOffset,
					DayStartsMs:               slices.Clone(cal.DayStartsMs),
					TzTransitionAtMs:          tzAtMs,
					TzTransitionOffsetMinutes: tzOffsets,
				},
			}}},
		})
	}
	c.applyRuntimeConfigToModel(uiLocale, fg, netAvail, netSig)

	sc := c.m.ensureSec()
	ui := &sc.ui
	ui.Initialized = true
	ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING
	defaultSrv := preserveServer
	if defaultSrv == "" && c.clientCfg != nil {
		defaultSrv = c.clientCfg.defaultServer
	}
	ui.EntryDefaultServer, ui.CreateServerInput, ui.JoinServerInput, ui.RecServerInput = defaultSrv, defaultSrv, defaultSrv, defaultSrv
	if intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_REJOIN_PAIRING {
		ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_JOIN
	} else {
		ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_ENTRY
	}
	sc.lastRuntimeEmitted, sc.lastRuntimeActive, sc.lastRuntimeRemoved = true, false, false
	sc.dirty.markAll()

	out := make([]*corev1.Effect, 0, len(stopEffects)+2)
	out = append(out, stopEffects...)
	out = append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_AccountRuntimeChanged{
		AccountRuntimeChanged: &corev1.AccountRuntimeChangedEffect{Server: defaultSrv},
	}}),
	)
	return out
}

// ---- Security Completion & Effect Routing ----

func (c *Core) processSecurityEffects(
	effects []*corev1.Effect,
	_ map[uint64]security.WorkflowMeta,
	bootErr security.BootstrapErrorMeta,
	nowMs int64,
	secOut *sync.StepResult,
) []*corev1.Effect {
	if c.m.sec == nil {
		if secEng := c.m.sync.SecurityEngine(); secEng != nil && secEng.HasWorkflowResults() {
			secEng.DrainWorkflowResults()
		}
		return effects
	}

	out := make([]*corev1.Effect, 0, len(effects))
	queue := effects
	for pass := 0; pass < 16 && (len(queue) > 0 || c.m.sync.SecurityEngine().HasWorkflowResults() || (c.m.sec != nil && c.m.sec.refreshDevicesRequested)); pass++ {
		if c.m.sec != nil && c.m.sec.refreshDevicesRequested {
			c.m.sec.refreshDevicesRequested = false
			prev, stepCtx := c.m.sync.BeginStep()
			c.m.sync.RefreshDevices(stepCtx, true)
			stepRes := c.m.sync.EndStep(prev, stepCtx)
			if secOut != nil {
				secOut.Merge(sync.StepResult{
					Dirty:                stepRes.Dirty,
					Settled:              stepRes.Settled,
					RemovedSessions:      stepRes.RemovedSessions,
					RemovedMachines:      stepRes.RemovedMachines,
					DemoSessionsReplaced: stepRes.DemoSessionsReplaced,
					DemoMachinesReplaced: stepRes.DemoMachinesReplaced,
				})
			}
			if len(stepRes.Effects) > 0 {
				c.decorateEffects(stepRes.Effects, stepRes.SecurityWorkflowMeta, stepRes.SecurityNotifyOutcomes, stepRes.SecurityBootstrapError, nowMs)
				queue = append(queue, stepRes.Effects...)
			}
		}

		var nextQueue []*corev1.Effect
		for _, res := range c.m.sync.SecurityEngine().DrainWorkflowResults() {
			sc := c.m.sec
			if sc == nil {
				continue
			}
			onDone, ok := sc.pendingActions[res.ID]
			if !ok {
				continue
			}
			delete(sc.pendingActions, res.ID)
			curBootErr := c.m.sync.SecurityEngine().BootstrapError()
			if curBootErr.Reason == security.WorkflowReasonNone && curBootErr.Raw == "" {
				curBootErr = bootErr
			}
			errTxt := screens.DecorateWorkflowResult(&res, curBootErr, nowMs)
			if res.Status != nil {
				sc.ui.Status = res.Status
			}
			prev, stepCtx := c.m.sync.BeginStep()
			extra := onDone(stepCtx, &res, errTxt)
			stepRes := c.m.sync.EndStep(prev, stepCtx)
			if secOut != nil {
				secOut.Merge(sync.StepResult{
					Dirty:                stepRes.Dirty,
					Settled:              stepRes.Settled,
					RemovedSessions:      stepRes.RemovedSessions,
					RemovedMachines:      stepRes.RemovedMachines,
					DemoSessionsReplaced: stepRes.DemoSessionsReplaced,
					DemoMachinesReplaced: stepRes.DemoMachinesReplaced,
				})
			}
			if len(stepRes.Effects) > 0 {
				c.decorateEffects(stepRes.Effects, stepRes.SecurityWorkflowMeta, stepRes.SecurityNotifyOutcomes, stepRes.SecurityBootstrapError, nowMs)
				nextQueue = append(nextQueue, stepRes.Effects...)
			}
			if len(extra) > 0 {
				c.decorateEffects(extra, stepRes.SecurityWorkflowMeta, stepRes.SecurityNotifyOutcomes, stepRes.SecurityBootstrapError, nowMs)
				nextQueue = append(nextQueue, extra...)
			}
		}

		for _, eff := range queue {
			if eff == nil {
				continue
			}
			switch k := eff.GetSecurity().GetEffect().(type) {
			case *corev1.SecurityEffect_SecurityStatusChanged:
				if k.SecurityStatusChanged != nil && k.SecurityStatusChanged.Status != nil {
					c.onSecurityStatusUpdated(k.SecurityStatusChanged.Status, &nextQueue)
				}
			case *corev1.SecurityEffect_SecurityWorkflowResult:
				if res := k.SecurityWorkflowResult; res != nil && res.Status != nil {
					c.onSecurityStatusUpdated(res.Status, &nextQueue)
				}
			}
			out = append(out, eff)
		}
		queue = nextQueue
	}
	if len(queue) > 0 {
		out = append(out, queue...)
	}
	if secEng := c.m.sync.SecurityEngine(); secEng != nil && secEng.HasWorkflowResults() {
		secEng.DrainWorkflowResults()
	}

	if sc := c.m.sec; sc != nil && c.reconcileAppRootFromSync(&out) {
		sc.dirty.AppRoot = true
	}
	return out
}

func (c *Core) onSecurityStatusUpdated(st *corev1.SecurityWorkflowStatus, emit *[]*corev1.Effect) {
	if st == nil {
		return
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	ui.Status = st
	if ui.Stage == corev1.AppRootStage_APP_ROOT_STAGE_READY && (st.Removed || st.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_REMOVED) {
		ui.Stage, ui.RemovalVerified = corev1.AppRootStage_APP_ROOT_STAGE_REMOVED, true
		c.emitRuntimeChangedIfNeeded(emit, false, true, st.Server, st.DeviceId, st.AccountId, false)
	}
	sc.dirty.AppRoot, sc.dirty.Onboarding, sc.dirty.AccountSecurity, sc.dirty.Handoff = true, true, true, true
	if ui.AddOpen {
		sc.dirty.AddDevice = true
	}
}

func (c *Core) buildDemoAppRoot() *corev1.AppRootViewModel {
	snap := c.m.sync.SecuritySnapshot()
	removed := c.m.sync.SyncRemoved()
	server := "https://ra.example.com"
	vm := &corev1.AppRootViewModel{
		Stage:             corev1.AppRootStage_APP_ROOT_STAGE_READY,
		Server:            server,
		DeviceId:          snap.SelfDeviceID,
		AccountId:         snap.SelfDeviceID,
		IsManager:         snap.IsManager,
		ShellRequirements: screens.CoreShellRequirements(),
	}
	if removed {
		vm.Stage = corev1.AppRootStage_APP_ROOT_STAGE_REMOVED
		vm.Removed = screens.BuildRemovedDeviceView(true, server, false, false, nil)
	}
	return vm
}

func (c *Core) reconcileAppRootFromSync(emit *[]*corev1.Effect) bool {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if !ui.Initialized {
		return false
	}
	syncRemoved := c.m.sync.SyncRemoved()
	if ui.Stage == corev1.AppRootStage_APP_ROOT_STAGE_READY && syncRemoved {
		ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_REMOVED
		if ui.Status != nil && ui.Status.Removed {
			ui.RemovalVerified = true
		}
		var srv, devID, accID string
		if ui.Status != nil {
			srv, devID, accID = ui.Status.Server, ui.Status.DeviceId, ui.Status.AccountId
		}
		c.emitRuntimeChangedIfNeeded(emit, false, true, srv, devID, accID, false)
		return true
	}
	if ui.Stage == corev1.AppRootStage_APP_ROOT_STAGE_REMOVED && !ui.RemovalVerified && !syncRemoved {
		ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_READY
		var srv, devID, accID string
		var needsRot bool
		if ui.Status != nil {
			srv, devID, accID, needsRot = ui.Status.Server, ui.Status.DeviceId, ui.Status.AccountId, ui.Status.NeedsRecoveryCodeRotation
		}
		c.emitRuntimeChangedIfNeeded(emit, true, false, srv, devID, accID, needsRot)
		return true
	}
	return false
}

func (c *Core) emitRuntimeChangedIfNeeded(emit *[]*corev1.Effect, active, removed bool, server, deviceID, accountID string, needsRotation bool) {
	sc := c.m.ensureSec()
	if sc.lastRuntimeEmitted &&
		sc.lastRuntimeActive == active &&
		sc.lastRuntimeRemoved == removed &&
		sc.lastRuntimeDeviceID == deviceID &&
		sc.lastRuntimeServer == server {
		return
	}
	sc.lastRuntimeEmitted, sc.lastRuntimeActive, sc.lastRuntimeRemoved = true, active, removed
	sc.lastRuntimeDeviceID, sc.lastRuntimeServer = deviceID, server
	*emit = append(*emit, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_AccountRuntimeChanged{
		AccountRuntimeChanged: &corev1.AccountRuntimeChangedEffect{
			Active:                active,
			Removed:               removed,
			Server:                server,
			DeviceId:              deviceID,
			AccountId:             accountID,
			NeedsRecoveryRotation: needsRotation,
		},
	}}),
	)
}

func (c *Core) enterReadyAccount(ctx *sync.StepContext, st *corev1.SecurityWorkflowStatus, adopted *security.AccountAdopted) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if st == nil && adopted != nil {
		st = c.m.sync.SecurityEngine().BuildWorkflowStatus()
		if st == nil {
			st = &corev1.SecurityWorkflowStatus{Bootstrap: corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY}
		}
	}
	var srv, devID, accID string
	var needsRot bool
	if st != nil {
		srv, devID, accID, needsRot = st.Server, st.DeviceId, st.AccountId, st.NeedsRecoveryCodeRotation
	}
	if adopted != nil {
		if adopted.Server != "" {
			srv = adopted.Server
		}
		if adopted.DeviceId != "" {
			devID = adopted.DeviceId
		}
		if adopted.AccountId != "" {
			accID = adopted.AccountId
		}
		needsRot = needsRot || adopted.NeedsRecoveryRotation
		if st != nil {
			st.Server, st.DeviceId, st.AccountId, st.NeedsRecoveryCodeRotation = srv, devID, accID, needsRot
		}
	}
	if st != nil {
		ui.Status = st
	}
	ui.Stage, ui.RemovalVerified = corev1.AppRootStage_APP_ROOT_STAGE_READY, false
	ui.CreateBusy, ui.CreateRecoveryCode, ui.CreateMissingCodeAck = false, "", false
	ui.JoinBusy, ui.JoinPendingRegistration, ui.JoinRegistering, ui.JoinPairingID = false, false, false, ""
	ui.RecBusy, ui.RecNewCode = false, ""
	sc.dirty.markAll()

	if st != nil && st.PendingOp != nil && st.PendingOp.HasDelivery && c.m.sync.SecurityEngine().IsForeground() {
		c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StartInitiatorDeliveryPoll(c.m.sync.NowMs(), st.PendingOp.DeliveryPairingId))
	}
	var out []*corev1.Effect
	if st != nil {
		out = append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityStatusChanged{SecurityStatusChanged: &corev1.SecurityStatusChangedEffect{Status: st}}}))
	}
	if srv != "" {
		out = append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_PersistLastServer{PersistLastServer: &corev1.PersistLastServerEffect{Server: srv}}}))
	}
	c.emitRuntimeChangedIfNeeded(&out, true, false, srv, devID, accID, needsRot)
	return out
}

func (c *Core) landInEmptyOnboarding(ctx *sync.StepContext, existingRepair bool, existingServer string) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING
	ui.JoinExistingRepair, ui.JoinExistingServer = existingRepair, existingServer
	if p := sc.initialPair; p != nil {
		sc.initialPair = nil
		ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_JOIN
		applyParsedPairLink(ui, p)
		c.startJoinPairing(ctx)
		return
	}
	if existingRepair && existingServer != "" {
		ui.Mode, ui.JoinServerInput = corev1.OnboardingMode_ONBOARDING_MODE_JOIN, existingServer
		return
	}
	ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_ENTRY
}

func (c *Core) syncRecoveryPhase(ctx *sync.StepContext, res *security.WorkflowResult) {
	ui := &c.m.ensureSec().ui
	var po *corev1.SecurityPendingOpSummary
	if res.Status != nil {
		po = res.Status.PendingOp
	}
	if res.Recovery != nil && res.Recovery.ReadyMs > 0 {
		ui.RecReadyMs = res.Recovery.ReadyMs
	} else if po != nil && po.RecoveryReadyMs > 0 {
		ui.RecReadyMs = po.RecoveryReadyMs
	}
	phase := screens.DeriveRecoveryPhase(res.Recovery, po)
	ui.RecPhase = phase
	switch phase {
	case corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE,
		corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_REJECTED:
		c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StopManagedPoll(security.PollRecoveryWindow))
	case corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_SUBMITTED_WAITING:
		if res.Recovery != nil || (po != nil && po.RecoveryId != "") {
			c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StartRecoveryWindowPoll(c.m.sync.NowMs(), ui.RecReadyMs))
		}
	}
}
