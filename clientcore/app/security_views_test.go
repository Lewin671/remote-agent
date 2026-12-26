package app

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/text"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func mustViewAppRoot(t *testing.T, c *Core) *corev1.AppRootViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_AppRoot{AppRoot: &corev1.AppRootScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(AppRoot): %v", err)
	}
	return vm.GetAppRoot()
}

func mustViewOnboarding(t *testing.T, c *Core) *corev1.OnboardingViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Onboarding{Onboarding: &corev1.OnboardingScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(Onboarding): %v", err)
	}
	return vm.GetOnboarding()
}

func mustViewAddDevice(t *testing.T, c *Core) *corev1.AddDeviceViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_AddDevice{AddDevice: &corev1.AddDeviceScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(AddDevice): %v", err)
	}
	return vm.GetAddDevice()
}

func mustViewAccountSecurity(t *testing.T, c *Core) *corev1.AccountSecurityViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_AccountSecurity{AccountSecurity: &corev1.AccountSecurityScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(AccountSecurity): %v", err)
	}
	return vm.GetAccountSecurity()
}

func mustViewHandoff(t *testing.T, c *Core) *corev1.HandoffViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Handoff{Handoff: &corev1.HandoffScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(Handoff): %v", err)
	}
	return vm.GetHandoff()
}

func mustViewExitConfirm(t *testing.T, c *Core) *corev1.ExitConfirmView {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_ExitConfirm{ExitConfirm: &corev1.ExitConfirmScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(ExitConfirm): %v", err)
	}
	return vm.GetExitConfirm()
}

func findStorageEffect(batch *corev1.EffectBatch, op corev1.SecurityStorageOp) *corev1.SecurityStorageEffect {
	if batch == nil {
		return nil
	}
	for _, eff := range batch.Effects {
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil && st.Op == op {
			return st
		}
	}
	return nil
}

func findPersistEffect(batch *corev1.EffectBatch) *corev1.RequestStoragePersistEffect {
	if batch == nil {
		return nil
	}
	for _, eff := range batch.Effects {
		if p := eff.GetSecurity().GetRequestStoragePersist(); p != nil {
			return p
		}
	}
	return nil
}

func findUnregisterPushEffect(batch *corev1.EffectBatch) *corev1.UnregisterPushOnExitEffect {
	if batch == nil {
		return nil
	}
	for _, eff := range batch.Effects {
		if u := eff.GetSecurity().GetUnregisterPushOnExit(); u != nil {
			return u
		}
	}
	return nil
}

func findClearCachesEffect(batch *corev1.EffectBatch) *corev1.ClearAccountCachesEffect {
	if batch == nil {
		return nil
	}
	for _, eff := range batch.Effects {
		if cl := eff.GetSecurity().GetClearAccountCaches(); cl != nil {
			return cl
		}
	}
	return nil
}

func findRuntimeChangedEffect(batch *corev1.EffectBatch) *corev1.AccountRuntimeChangedEffect {
	if batch == nil {
		return nil
	}
	for _, eff := range batch.Effects {
		if rc := eff.GetSecurity().GetAccountRuntimeChanged(); rc != nil {
			return rc
		}
	}
	return nil
}

func findSecurityRPCEffect(batch *corev1.EffectBatch, method corev1.RelayRpcMethod) *corev1.RelayRpcEffect {
	if batch == nil {
		return nil
	}
	for _, eff := range batch.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == method {
			return r
		}
	}
	return nil
}

func makeRelayDetailBytes(reason v1.RelayErrorReason) []security.RpcErrorDetail {
	raw, err := proto.Marshal(&v1.RelayErrorDetail{Reason: reason})
	if err != nil {
		panic(err)
	}
	return []security.RpcErrorDetail{{
		TypeName: "remoteagent.v1.RelayErrorDetail",
		Value:    raw,
	}}
}

func TestClientInitBootstrapStages(t *testing.T) {
	t.Run("EmptyStorageLandsInOnboardingEntry", func(t *testing.T) {
		c := New()
		batch := c.Dispatch(&corev1.Event{
			NowMs: 1000,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
				ClientInit: &corev1.ClientInitEvent{
					UiLocale:              "zh-CN",
					Platform:              "web",
					DeviceDescription:     "Chrome",
					Foreground:            true,
					NetworkAvailable:      true,
					DefaultServer:         "https://ra.example.com",
					RequestStoragePersist: true,
				},
			}}},
		})
		if got := mustViewAppRoot(t, c).Stage; got != corev1.AppRootStage_APP_ROOT_STAGE_LOADING {
			t.Fatalf("stage before storage reply = %v, want LOADING", got)
		}
		bootEff := findStorageEffect(batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		if bootEff == nil {
			t.Fatal("expected READ_BOOTSTRAP storage effect")
		}
		resBatch := c.Dispatch(&corev1.Event{
			NowMs: 1050,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: bootEff.OpId},
			}}},
		})
		// Internal workflow result must NOT leak to shell.
		for _, eff := range resBatch.Effects {
			if eff.GetSecurity().GetSecurityWorkflowResult() != nil {
				t.Fatalf("internal SecurityWorkflowResult leaked to shell: %+v", eff.GetSecurity().GetSecurityWorkflowResult())
			}
		}
		root := mustViewAppRoot(t, c)
		if root.Stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING {
			t.Fatalf("stage = %v, want ONBOARDING", root.Stage)
		}
		ob := mustViewOnboarding(t, c)
		if ob.Mode != corev1.OnboardingMode_ONBOARDING_MODE_ENTRY {
			t.Fatalf("mode = %v, want ENTRY", ob.Mode)
		}
		if ob.Create.ServerInput != "https://ra.example.com" || ob.Join.ServerInput != "https://ra.example.com" {
			t.Fatalf("default server not prefilled: create=%q join=%q", ob.Create.ServerInput, ob.Join.ServerInput)
		}
	})

	t.Run("StorageReadErrorSetsCanResetFalse", func(t *testing.T) {
		c := New()
		batch := c.Dispatch(&corev1.Event{
			NowMs: 1000,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
				ClientInit: &corev1.ClientInitEvent{Platform: "android", Foreground: true, NetworkAvailable: true},
			}}},
		})
		bootEff := findStorageEffect(batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		c.Dispatch(&corev1.Event{
			NowMs: 1050,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{
					OpId:  bootEff.OpId,
					Error: "keystore locked",
				},
			}}},
		})
		root := mustViewAppRoot(t, c)
		if root.Stage != corev1.AppRootStage_APP_ROOT_STAGE_BOOTSTRAP_ERROR {
			t.Fatalf("stage = %v, want BOOTSTRAP_ERROR", root.Stage)
		}
		if root.BootstrapError == nil || !root.BootstrapError.CanRetry || root.BootstrapError.CanReset {
			t.Fatalf("storage error must set can_retry=true, can_reset=false; got %+v", root.BootstrapError)
		}
		if got := root.BootstrapError.GetMessage(); got.GetKey() != text.KeyErrorsThisDeviceSSecurityStateCouldNotBeVerified {
			t.Fatalf("message = %+v, want words instead of the store's diagnostic", got)
		}
	})

	t.Run("CorruptRecordAllowsReset", func(t *testing.T) {
		c := New()
		batch := c.Dispatch(&corev1.Event{
			NowMs: 1000,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
				ClientInit: &corev1.ClientInitEvent{Platform: "web", Foreground: true, NetworkAvailable: true},
			}}},
		})
		bootEff := findStorageEffect(batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		c.Dispatch(&corev1.Event{
			NowMs: 1050,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{
					OpId: bootEff.OpId,
					Entries: []*corev1.SecurityStorageEntry{{
						Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
						Key:      "record",
						Revision: "1",
						Data:     []byte("corrupt-bytes"),
					}},
				},
			}}},
		})
		root := mustViewAppRoot(t, c)
		if root.Stage != corev1.AppRootStage_APP_ROOT_STAGE_BOOTSTRAP_ERROR {
			t.Fatalf("stage = %v, want BOOTSTRAP_ERROR", root.Stage)
		}
		if root.BootstrapError == nil || !root.BootstrapError.CanReset {
			t.Fatalf("corrupt record must allow reset; got %+v", root.BootstrapError)
		}
	})

	t.Run("InitialPairURLParsesAndAutoSubmits", func(t *testing.T) {
		c := New()
		var commit [32]byte
		commit[0] = 0xab
		pairURL := security.FormatPairLink("https://remote-agent.top", "https://ra.example.com", "12345678", commit)
		batch := c.Dispatch(&corev1.Event{
			NowMs: 1000,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
				ClientInit: &corev1.ClientInitEvent{
					Platform:         "web",
					Foreground:       true,
					NetworkAvailable: true,
					InitialUrl:       pairURL,
				},
			}}},
		})
		bootEff := findStorageEffect(batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		resBatch := c.Dispatch(&corev1.Event{
			NowMs: 1050,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: bootEff.OpId},
			}}},
		})
		ob := mustViewOnboarding(t, c)
		if ob.Mode != corev1.OnboardingMode_ONBOARDING_MODE_JOIN {
			t.Fatalf("mode = %v, want JOIN", ob.Mode)
		}
		if ob.Join.FormattedCode != "1234 5678" || ob.Join.ServerInput != "https://ra.example.com" {
			t.Fatalf("parsed join fields = (%q, %q)", ob.Join.FormattedCode, ob.Join.ServerInput)
		}
		if ob.Join.Step != corev1.JoinPairingStep_JOIN_PAIRING_STEP_WORKING {
			t.Fatalf("step = %v, want WORKING", ob.Join.Step)
		}
		// Provide entropy and answer the 3 KeyGenerate effects (Ed, X, EphemX) with real keys before PEEK_PAIRING.
		entBytes := make([]byte, 256)
		_, _ = rand.Read(entBytes)
		curBatch := c.Dispatch(&corev1.Event{
			NowMs: 1060,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
				EntropyProvided: &corev1.EntropyProvided{RandomBytes: entBytes},
			}}},
		})
		for step := 0; step < 6; step++ {
			var kg *corev1.SecurityKeyGenerateEffect
			for _, eff := range curBatch.Effects {
				if g := eff.GetSecurity().GetSecurityKeyGenerate(); g != nil {
					kg = g
					break
				}
			}
			if kg == nil {
				break
			}
			var pub []byte
			switch kg.KeyKind {
			case corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLKEM,
				corev1.SecurityKeyKind_SECURITY_KEY_KIND_CANDIDATE_MLKEM,
				corev1.SecurityKeyKind_SECURITY_KEY_KIND_EPHEMERAL_MLKEM:
				pub = make([]byte, devicesec.MLKEM768PublicKeySize)
			case corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLDSA,
				corev1.SecurityKeyKind_SECURITY_KEY_KIND_CANDIDATE_MLDSA:
				pub = make([]byte, devicesec.MLDSA65PublicKeySize)
			default:
				pub, _, _ = ed25519.GenerateKey(rand.Reader)
			}
			curBatch = c.Dispatch(&corev1.Event{
				NowMs: int64(1070 + step),
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyGenerated{
					SecurityKeyGenerated: &corev1.SecurityKeyGeneratedEvent{
						OpId:      kg.OpId,
						PublicKey: pub,
					},
				}}},
			})
		}
		// Should have issued PEEK_PAIRING RPC.
		peek := findSecurityRPCEffect(resBatch, corev1.RelayRpcMethod_RELAY_RPC_METHOD_PEEK_PAIRING)
		if peek == nil {
			peek = findSecurityRPCEffect(curBatch, corev1.RelayRpcMethod_RELAY_RPC_METHOD_PEEK_PAIRING)
		}
		if peek == nil {
			t.Fatal("expected PEEK_PAIRING RPC on auto-submit")
		}
		// Simulate structured PAIRING_INVALID_OR_EXPIRED error -> structured REFILL banner.
		c.Dispatch(&corev1.Event{
			NowMs: 1100,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: testrelay.ConnectErrorResult(
					peek.OpId,
					security.ConnectCodeNotFound,
					"opaque",
					makeRelayDetailBytes(v1.RelayErrorReason_RELAY_ERROR_REASON_PAIRING_INVALID_OR_EXPIRED)...,
				),
			}}},
		})
		ob2 := mustViewOnboarding(t, c)
		if ob2.Join.Banner == nil || !ob2.Join.Banner.Visible || ob2.Join.Banner.Action != corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_REFILL {
			t.Fatalf("expected REFILL banner, got %+v", ob2.Join.Banner)
		}
		if ob2.Join.Banner.Text.GetKey() != text.KeySecurityThePairingCodeIsWrongOrHasAlreadyBeen {
			t.Fatalf("banner key = %q, want pairing invalid key", ob2.Join.Banner.Text.GetKey())
		}
	})
}

func TestOnboardingStoragePersistGatingAndManualCodeEditClearsCommitHint(t *testing.T) {
	c := New()
	batch := c.Dispatch(&corev1.Event{
		NowMs: 1000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
			ClientInit: &corev1.ClientInitEvent{
				Platform:              "web",
				Foreground:            true,
				NetworkAvailable:      true,
				DefaultServer:         "https://ra.example.com",
				RequestStoragePersist: true,
			},
		}}},
	})
	bootEff := findStorageEffect(batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	c.Dispatch(&corev1.Event{
		NowMs: 1010,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: bootEff.OpId},
		}}},
	})

	// Switch to CREATE and submit -> must emit RequestStoragePersistEffect first.
	c.Dispatch(&corev1.Event{
		NowMs: 1020,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingSetMode{
			OnboardingSetMode: &corev1.OnboardingSetModeAction{Mode: corev1.OnboardingMode_ONBOARDING_MODE_CREATE},
		}}},
	})
	subBatch := c.Dispatch(&corev1.Event{
		NowMs: 1030,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingCreateSubmit{
			OnboardingCreateSubmit: &corev1.OnboardingCreateSubmitAction{ServerInput: "https://ra.example.com"},
		}}},
	})
	persistEff := findPersistEffect(subBatch)
	if persistEff == nil {
		t.Fatal("expected RequestStoragePersistEffect before prepareCreation when request_storage_persist=true")
	}
	// Ack persist result -> core records persistence state and proceeds with key generation / entropy.
	c.Dispatch(&corev1.Event{
		NowMs: 1040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_StoragePersistResult{
			StoragePersistResult: &corev1.StoragePersistResultEvent{OpId: persistEff.OpId, Persisted: false},
		}}},
	})
	ob := mustViewOnboarding(t, c)
	if !ob.Create.HasPersistenceResult || ob.Create.StoragePersisted {
		t.Fatalf("persistence flags = (%v, %v), want (true, false)", ob.Create.HasPersistenceResult, ob.Create.StoragePersisted)
	}

	// Verify manual code edit clears commit hint.
	sc := c.m.ensureSec()
	sc.ui.JoinCommitHint = []byte{1, 2, 3, 4}
	sc.ui.JoinCodeDigits = "12345678"
	c.Dispatch(&corev1.Event{
		NowMs: 1050,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingJoinEdit{
			OnboardingJoinEdit: &corev1.OnboardingJoinEditAction{HasCodeInput: true, CodeInput: "87654321"},
		}}},
	})
	if len(sc.ui.JoinCommitHint) != 0 {
		t.Fatal("manual code edit must clear JoinCommitHint")
	}
	if mustViewOnboarding(t, c).Join.FormattedCode != "8765 4321" {
		t.Fatalf("formatted code = %q, want '8765 4321'", mustViewOnboarding(t, c).Join.FormattedCode)
	}
}

// buildRealReadyBootstrap builds a cryptographically valid v4 PersistedRecord (signed genesis +
// lease with real Ed25519/X25519 keys) and returns the storage entries and device keys needed to
// bootstrap Core cleanly into APP_ROOT_STAGE_READY without mutating internal UI fields.
func buildRealReadyBootstrap(t *testing.T, server string, nowMs int64) (
	recBytes []byte,
	devEdPub []byte,
	devXPub []byte,
	devXPriv *ecdh.PrivateKey,
	deviceID string,
) {
	t.Helper()
	recBytes, actor := buildRealReadyBootstrapActor(t, server, nowMs)
	return recBytes, actor.edP, slices.Clone(actor.xPub[:]), actor.x, actor.id
}

func buildRealReadyBootstrapActor(t *testing.T, server string, nowMs int64) (recBytes []byte, actor appTestActor) {
	t.Helper()
	actor = newAppTestActor(t, 0x31)
	recActor := newAppTestActor(t, 0x32)
	domain := devicesec.Digest("test-domain", actor.edP)
	epochSecret := bytes.Repeat([]byte{0x33}, 32)
	s0, rawState := buildAppPQGenesis(t, actor.id, domain, actor, recActor, epochSecret, uint64(nowMs-1_000))
	pin, err := s0.Pin()
	if err != nil {
		t.Fatal(err)
	}
	leaseRaw := buildAppPQLease(t, s0, actor, uint64(nowMs-1_000))
	rec := &security.PersistedRecord{
		Server:            server,
		Pin:               pin,
		MemberID:          actor.id,
		Member:            true,
		States:            [][]byte{rawState},
		RecoveryProofs:    [][]byte{nil},
		Lease:             leaseRaw,
		DeviceMLKemPub:    slices.Clone(actor.mlkemPub),
		AuthorityMLDSAPub: slices.Clone(actor.mldsaPub),
		PQBindSeq:         1,
		PQBindUploadedSeq: 1,
	}
	recBytes, err = rec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return recBytes, actor
}

// bootstrapCoreToReady runs ClientInit + READ_BOOTSTRAP + real hybrid KEM KeyAgree to land Core in READY.
func bootstrapCoreToReady(t *testing.T, c *Core, server, locale string, nowMs int64) (
	recBytes []byte,
	devEdPub []byte,
	devXPub []byte,
	devXPriv *ecdh.PrivateKey,
	deviceID string,
) {
	t.Helper()
	var actor appTestActor
	recBytes, actor = buildRealReadyBootstrapActor(t, server, nowMs)
	devEdPub, devXPub, devXPriv, deviceID = actor.edP, slices.Clone(actor.xPub[:]), actor.x, actor.id
	batch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs,
		MonoMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
			ClientInit: &corev1.ClientInitEvent{
				UiLocale:              locale,
				Platform:              "web",
				DeviceDescription:     "Chrome",
				InlineCrypto:          true,
				Foreground:            true,
				NetworkAvailable:      true,
				DefaultServer:         server,
				RequestStoragePersist: false,
			},
		}}},
	})
	bootEff := findStorageEffect(batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if bootEff == nil {
		t.Fatal("expected READ_BOOTSTRAP on ClientInit")
	}
	cur := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: nowMs + 10,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:           bootEff.OpId,
				HasDeviceEd:    true,
				DeviceEdPub:    devEdPub,
				HasDeviceX:     true,
				DeviceXPub:     devXPub,
				HasDeviceMlkem: true,
				DeviceMlkemPub: actor.mlkemPub,
				HasDeviceMldsa: true,
				DeviceMldsaPub: actor.mldsaPub,
				Entries: []*corev1.SecurityStorageEntry{{
					Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
					Key:      "record",
					Revision: "1",
					Data:     recBytes,
				}},
			},
		}}},
	})
	for step := 0; step < 4; step++ {
		var ka *corev1.SecurityKeyAgreeEffect
		for _, eff := range cur.Effects {
			if g := eff.GetSecurity().GetSecurityKeyAgree(); g != nil {
				ka = g
				break
			}
		}
		if ka == nil {
			break
		}
		shared := actor.agreeEffect(t, ka)
		cur = c.Dispatch(&corev1.Event{
			NowMs:  nowMs + 20 + int64(step),
			MonoMs: nowMs + 20 + int64(step),
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{
				SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{
					OpId:   ka.OpId,
					Shared: shared,
				},
			}}},
		})
	}
	if got := mustViewAppRoot(t, c).Stage; got != corev1.AppRootStage_APP_ROOT_STAGE_READY {
		t.Fatalf("stage after real bootstrap = %v, want READY", got)
	}
	return recBytes, devEdPub, devXPub, devXPriv, deviceID
}

// bootstrapCoreToReadyWithMachine extends bootstrapCoreToReady with a trusted Machine member at epoch 2
// so SealEnvelopeTag(devicesec.Command) can seal Forward commands targeting machineID.
func bootstrapCoreToReadyWithMachine(t *testing.T, c *Core, server, locale string, nowMs int64) (
	recBytes []byte,
	devEdPub []byte,
	devXPub []byte,
	devXPriv *ecdh.PrivateKey,
	deviceID string,
	machineID string,
) {
	t.Helper()
	client := newAppTestActor(t, 0x35)
	machine := newAppTestActor(t, 0x36)
	recActor := newAppTestActor(t, 0x37)
	deviceID = client.id
	machineID = machine.id
	domain := devicesec.Digest("test-domain-m", client.edP)
	epochSecret := bytes.Repeat([]byte{0x38}, 32)
	actors := map[string]appTestActor{client.id: client, machine.id: machine}
	s0, s0Raw := buildAppPQGenesis(t, deviceID, domain, client, recActor, epochSecret, uint64(nowMs-2_000))
	s1, s1Raw := buildAppPQNextState(t, s0, client, []devicesec.Member{client.member(devicesec.Client), machine.member(devicesec.Machine)}, nil, epochSecret, epochSecret, uint64(nowMs-1_000), actors)
	pin, err := s0.Pin()
	if err != nil {
		t.Fatal(err)
	}
	leaseRaw := buildAppPQLease(t, s1, client, uint64(nowMs-1_000))
	rec := &security.PersistedRecord{
		Server:            server,
		Pin:               pin,
		MemberID:          deviceID,
		Member:            true,
		States:            [][]byte{s0Raw, s1Raw},
		RecoveryProofs:    [][]byte{nil, nil},
		Lease:             leaseRaw,
		DeviceMLKemPub:    slices.Clone(client.mlkemPub),
		AuthorityMLDSAPub: slices.Clone(client.mldsaPub),
		PQBindSeq:         1,
		PQBindUploadedSeq: 1,
	}
	recBytes, err = rec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	devEdPub, devXPub, devXPriv = client.edP, slices.Clone(client.xPub[:]), client.x
	batch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs,
		MonoMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
			ClientInit: &corev1.ClientInitEvent{
				UiLocale:              locale,
				Platform:              "web",
				DeviceDescription:     "Chrome",
				InlineCrypto:          true,
				Foreground:            true,
				NetworkAvailable:      true,
				DefaultServer:         server,
				RequestStoragePersist: false,
			},
		}}},
	})
	bootEff := findStorageEffect(batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if bootEff == nil {
		t.Fatal("expected READ_BOOTSTRAP on ClientInit")
	}
	cur := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: nowMs + 10,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:           bootEff.OpId,
				HasDeviceEd:    true,
				DeviceEdPub:    devEdPub,
				HasDeviceX:     true,
				DeviceXPub:     devXPub,
				HasDeviceMlkem: true,
				DeviceMlkemPub: client.mlkemPub,
				HasDeviceMldsa: true,
				DeviceMldsaPub: client.mldsaPub,
				Entries: []*corev1.SecurityStorageEntry{{
					Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
					Key:      "record",
					Revision: "1",
					Data:     recBytes,
				}},
			},
		}}},
	})
	for step := 0; step < 6; step++ {
		var ka *corev1.SecurityKeyAgreeEffect
		for _, eff := range cur.Effects {
			if g := eff.GetSecurity().GetSecurityKeyAgree(); g != nil {
				ka = g
				break
			}
		}
		if ka == nil {
			break
		}
		shared := client.agreeEffect(t, ka)
		cur = c.Dispatch(&corev1.Event{
			NowMs:  nowMs + 20 + int64(step),
			MonoMs: nowMs + 20 + int64(step),
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{
				SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{
					OpId:   ka.OpId,
					Shared: shared,
				},
			}}},
		})
	}
	if vm := mustViewAppRoot(t, c); vm.Stage != corev1.AppRootStage_APP_ROOT_STAGE_READY {
		t.Fatalf("expected READY after bootstrapCoreToReadyWithMachine, got %v", vm.Stage)
	}
	return recBytes, devEdPub, devXPub, devXPriv, deviceID, machineID
}

func TestTwoPhaseExitRiskReCheckAndFullIsolationReset(t *testing.T) {
	c := New()
	// 1. Reach READY through real ClientInit + signed v4 PersistedRecord + X25519 unlock (never mutating sc.ui.Stage).
	recBytes, devEdPub, devXPub, _, deviceID := bootstrapCoreToReady(t, c, "https://acct-a.example.com", "en", 10_000)
	c.m.sync.SecurityEngine().SetAuthToken("secret-token-acct-a", 10_000+7*86_400_000)
	if _, ok := c.m.sync.SecurityEngine().CurrentHeadHash(); !ok {
		t.Fatal("expected verified head hash after real bootstrap")
	}

	// Populate Account A runtime machine/session and an active timer.
	c.Dispatch(&corev1.Event{
		NowMs:  10_100,
		MonoMs: 10_100,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	prev, sctx := c.m.sync.BeginStep()
	c.m.sync.ScheduleAppTimer(sctx, corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE, "sess-a-1", 5000)
	c.m.sync.EndStep(prev, sctx)

	// 2. Request exit (LEAVE_ACCOUNT) -> checkExitAdviceOp re-reads storage -> ONLY_MANAGER (sole managing client).
	reqBatch := c.Dispatch(&corev1.Event{
		NowMs: 10_200,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{
			ExitRequest: &corev1.ExitRequestAction{
				Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT,
				Server: "https://acct-a.example.com",
			},
		}}},
	})
	check1 := findStorageEffect(reqBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if check1 == nil {
		t.Fatal("initial CheckExitAdvice must re-read storage")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 10_205,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:        check1.OpId,
				HasDeviceEd: true,
				DeviceEdPub: devEdPub,
				HasDeviceX:  true,
				DeviceXPub:  devXPub,
				Entries: []*corev1.SecurityStorageEntry{{
					Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
					Key:      "record",
					Revision: "1",
					Data:     recBytes,
				}},
			},
		}}},
	})
	exView := mustViewExitConfirm(t, c)
	if exView.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM ||
		exView.WarningBody.GetKey() != text.KeySecurityThisDeviceIsTheOnlyManagingClientTransferManagement {
		t.Fatalf("after initial check: step=%v warning=%+v", exView.Step, exView.WarningBody)
	}

	// 3. Before user clicks confirm, another tab writes a pending security op to storage!
	// Two-phase re-check MUST re-read storage, detect escalation (ONLY_MANAGER -> UNRESOLVED_SECURITY_OP),
	// and hold in AWAITING_CONFIRM instead of executing exit.
	pendingOpData, err := (&security.PersistedOperation{
		ID:       "op-other-tab",
		Kind:     security.PendingOpKindState,
		Phase:    security.PendingOpPhasePrepared,
		Server:   "https://acct-a.example.com",
		MemberID: deviceID,
		Revision: 1,
	}).Encode()
	if err != nil {
		t.Fatalf("Encode pending op: %v", err)
	}
	recheckBatch := c.Dispatch(&corev1.Event{
		NowMs:  10_220,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: true}}}},
	})
	check2 := findStorageEffect(recheckBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if check2 == nil {
		t.Fatal("second-phase exit confirm must re-read storage to detect cross-tab pending ops")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 10_225,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:        check2.OpId,
				HasDeviceEd: true,
				DeviceEdPub: devEdPub,
				HasDeviceX:  true,
				DeviceXPub:  devXPub,
				Entries: []*corev1.SecurityStorageEntry{
					{
						Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
						Key:      "record",
						Revision: "1",
						Data:     recBytes,
					},
					{
						Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_OPERATION,
						Key:      "pending",
						Revision: "1",
						Data:     pendingOpData,
					},
				},
			},
		}}},
	})
	exView2 := mustViewExitConfirm(t, c)
	if exView2.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM ||
		exView2.WarningBody.GetKey() != text.KeySecurityTheSecurityOperationSOutcomeIsUnverifiedContinueThe {
		t.Fatalf("risk escalation must require re-confirm with unresolved warning: step=%v warning=%+v", exView2.Step, exView2.WarningBody)
	}

	// 4. User confirms again with matching risk -> re-reads storage -> emits UnregisterPushOnExitEffect with cached token.
	confirm2Batch := c.Dispatch(&corev1.Event{
		NowMs:  10_240,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: true}}}},
	})
	check3 := findStorageEffect(confirm2Batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if check3 == nil {
		t.Fatal("expected storage re-read on second confirm")
	}
	pushBatch := c.Dispatch(&corev1.Event{
		NowMs: 10_245,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:        check3.OpId,
				HasDeviceEd: true,
				DeviceEdPub: devEdPub,
				HasDeviceX:  true,
				DeviceXPub:  devXPub,
				Entries: []*corev1.SecurityStorageEntry{
					{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes},
					{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_OPERATION, Key: "pending", Revision: "1", Data: pendingOpData},
				},
			},
		}}},
	})
	pushEff := findUnregisterPushEffect(pushBatch)
	if pushEff == nil || pushEff.OpId == 0 {
		t.Fatalf("expected UnregisterPushOnExitEffect, got %+v", pushEff)
	}

	// 5. Shell acks PushUnregistered -> Core runs ClearSecurity.
	clearSecBatch := c.Dispatch(&corev1.Event{
		NowMs:  10_260,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{PushUnregistered: &corev1.PushUnregisteredEvent{OpId: pushEff.OpId}}}},
	})
	clearAllEff := findStorageEffect(clearSecBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL)
	if clearAllEff == nil {
		t.Fatal("expected CLEAR_ALL storage effect after PushUnregistered")
	}
	lastOldSecOpID := clearAllEff.OpId

	// 6. Shell acks CLEAR_ALL -> Core emits PersistLastServer + ClearAccountCachesEffect.
	clearCacheBatch := c.Dispatch(&corev1.Event{
		NowMs: 10_270,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: clearAllEff.OpId},
		}}},
	})
	cacheEff := findClearCachesEffect(clearCacheBatch)
	if cacheEff == nil || cacheEff.PreserveServer != "https://acct-a.example.com" {
		t.Fatalf("expected ClearAccountCachesEffect preserving server, got %+v", cacheEff)
	}

	// 7. Shell acks AccountCachesCleared -> Core executes IN-PLACE RESET!
	resetBatch := c.Dispatch(&corev1.Event{
		NowMs: 10_280,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountCachesCleared{
			AccountCachesCleared: &corev1.AccountCachesClearedEvent{OpId: cacheEff.OpId},
		}}},
	})
	canceledGrace := false
	for _, eff := range resetBatch.Effects {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE && ct.Key == "sess-a-1" {
			canceledGrace = true
		}
	}
	if !canceledGrace {
		t.Fatal("in-place exit reset must emit CancelTimerEffect for Account A's active timers")
	}
	rtEff := findRuntimeChangedEffect(resetBatch)
	if rtEff == nil || rtEff.Active || rtEff.Removed {
		t.Fatalf("expected AccountRuntimeChangedEffect(active=false, removed=false), got %+v", rtEff)
	}

	// Verify keys, cached auth token, verified head, and Account A state are ALL completely cleared!
	if tok := c.m.sync.SecurityEngine().CachedAuthToken(); tok != "" {
		t.Fatalf("CachedAuthToken after reset = %q, want empty", tok)
	}
	if _, ok := c.m.sync.SecurityEngine().CurrentHeadHash(); ok {
		t.Fatal("CurrentHeadHash must be cleared after exit reset")
	}
	rootAfter := mustViewAppRoot(t, c)
	if rootAfter.Stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING || rootAfter.DeviceId != "" || rootAfter.AccountId != "" {
		t.Fatalf("AppRoot after exit reset = %+v", rootAfter)
	}
	obAfter := mustViewOnboarding(t, c)
	if obAfter.Mode != corev1.OnboardingMode_ONBOARDING_MODE_ENTRY || obAfter.Create.ServerInput != "https://acct-a.example.com" {
		t.Fatalf("Onboarding after exit reset = mode:%v server:%q", obAfter.Mode, obAfter.Create.ServerInput)
	}
	if c.m.state.UILocale != "en" {
		t.Fatalf("non-account UILocale must be preserved across exit reset, got %q", c.m.state.UILocale)
	}

	// 8. Verify monotonic op_id preservation: starting a new op on Account B allocates op_id > lastOldSecOpID,
	// and delivering a late old op_id from Account A is silently ignored!
	retryBatch := c.Dispatch(&corev1.Event{
		NowMs:  10_300,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AppRootRetryBootstrap{AppRootRetryBootstrap: &corev1.AppRootRetryBootstrapAction{}}}},
	})
	newBootEff := findStorageEffect(retryBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if newBootEff == nil || newBootEff.OpId <= lastOldSecOpID {
		t.Fatalf("post-reset op_id = %v must be > pre-reset op_id %d", newBootEff, lastOldSecOpID)
	}
	// Late storage error carrying an old Account A op_id must be ignored and NOT fail Account B's bootstrap!
	c.Dispatch(&corev1.Event{
		NowMs: 10_305,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: check1.OpId, Error: "stale-account-a-error"},
		}}},
	})
	if mustViewAppRoot(t, c).Stage != corev1.AppRootStage_APP_ROOT_STAGE_LOADING {
		t.Fatalf("late Account A result must be ignored; stage=%v", mustViewAppRoot(t, c).Stage)
	}
	// Now deliver Account B's matching op_id -> lands cleanly in ONBOARDING.
	c.Dispatch(&corev1.Event{
		NowMs: 10_310,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: newBootEff.OpId},
		}}},
	})
	if mustViewAppRoot(t, c).Stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING {
		t.Fatalf("Account B bootstrap should complete cleanly, stage=%v", mustViewAppRoot(t, c).Stage)
	}
}

func TestExternalLogoutResetsCoreInPlaceAndIsolatesNewAccount(t *testing.T) {
	c := New()
	bootstrapCoreToReady(t, c, "https://acct-a.example.com", "zh-CN", 20_000)
	c.m.sync.SecurityEngine().SetAuthToken("tok-a", 999_999)
	// Also seed a machine into Account A's world via bootstrap cache.
	c.Dispatch(&corev1.Event{
		NowMs: 20_100,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheBootstrapLoaded{
			CacheBootstrapLoaded: &corev1.CacheBootstrapLoadedEvent{
				RawMachines: testrelay.MustRawSlice([]*v1.Machine{{Id: "mach-a", Online: true}}),
			},
		}}},
	})
	prev, sctx := c.m.sync.BeginStep()
	c.m.sync.ScheduleAppTimer(sctx, corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE, "sess-ext-a", 5000)
	c.m.sync.EndStep(prev, sctx)

	// Another tab broadcasts logout -> ExternalLogoutEvent runs the exact same executeInPlaceExitReset path.
	extBatch := c.Dispatch(&corev1.Event{
		NowMs:  20_200,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{ExternalLogout: &corev1.ExternalLogoutEvent{}}}},
	})
	rtEff := findRuntimeChangedEffect(extBatch)
	if rtEff == nil || rtEff.Active || rtEff.Removed {
		t.Fatalf("ExternalLogout must emit AccountRuntimeChanged(active=false, removed=false), got %+v", rtEff)
	}
	if mustViewAppRoot(t, c).Stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING {
		t.Fatalf("stage after ExternalLogout = %v, want ONBOARDING", mustViewAppRoot(t, c).Stage)
	}
	if c.m.sync.SecurityEngine().CachedAuthToken() != "" {
		t.Fatal("ExternalLogout must clear cached auth token")
	}
	if _, ok := c.m.sync.SecurityEngine().CurrentHeadHash(); ok {
		t.Fatal("ExternalLogout must clear verified head hash")
	}
	if c.m.state.UILocale != "zh-CN" {
		t.Fatalf("ExternalLogout must preserve UILocale, got %q", c.m.state.UILocale)
	}
	// Seed Account B -> zero Account A machines/sessions/security state visible.
	c.Dispatch(&corev1.Event{
		NowMs: 21_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-b",
					AuthorityDeviceId: "dev-b",
					TrustedMachineIds: []string{"mach-b"},
					TrustedClientIds:  []string{"dev-b"},
				},
				Machines: []*corev1.DemoMachine{{MachineId: "mach-b", Online: true, RawMeta: testrelay.MustRaw(&v1.MachineMeta{Hostname: "Mac-B"})}},
			},
		}}},
	})
	dv, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Devices{Devices: &corev1.DevicesScreenRequest{}}})
	if err != nil {
		t.Fatal(err)
	}
	if dv.GetDevices().AuthorityDeviceId != "dev-b" || len(dv.GetDevices().Computers) != 1 || dv.GetDevices().Computers[0].MachineId != "mach-b" {
		t.Fatalf("Account B contaminated after ExternalLogout: auth=%q computers=%+v", dv.GetDevices().AuthorityDeviceId, dv.GetDevices().Computers)
	}
}

func TestInPlaceExitResetPreservesAllMonotonicCounters(t *testing.T) {
	c := New()
	bootstrapCoreToReady(t, c, "https://acct-a.example.com", "en", 30_000)

	// Advance all 12 shell-visible monotonic counters in Account A.
	prev, sctx := c.m.sync.BeginStep()
	oldTimerID := c.m.sync.ScheduleAppTimer(sctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, "acct-a-timer", 5_000)
	c.m.sync.EndStep(prev, sctx)
	if oldTimerID == 0 {
		t.Fatal("expected non-zero Account A timer ID")
	}

	c.m.sync.SetNextDirectSendSeq(11)
	c.m.sync.SetTransportCounters(transport.CoordinatorCounters{
		NextAgreeOp:  12,
		NextSignOp:   13,
		NextPCID:     14,
		NextTicketID: 15,
		NextRound:    16,
	})
	c.m.nextScheduleCacheOpID = 17
	oldAttOpID := c.m.ensureAttachments().allocOpID()
	oldSFOpID := c.m.ensureSharedFiles().allocOpID()
	extraA := c.m.ensureSettings()
	extraA.NextPushApplyOpID = 18
	extraA.NextDirectPrefOpID = 19

	// Trigger in-place exit reset via ExternalLogout.
	c.Dispatch(&corev1.Event{
		NowMs:  30_500,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{ExternalLogout: &corev1.ExternalLogoutEvent{}}}},
	})

	// Verify all 12 counters on Account B stay strictly above Account A's high-water marks.
	prevB, sctxB := c.m.sync.BeginStep()
	newTimerID := c.m.sync.ScheduleAppTimer(sctxB, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, "acct-b-timer", 5_000)
	c.m.sync.EndStep(prevB, sctxB)
	if newTimerID <= oldTimerID {
		t.Fatalf("new timer ID %d <= old timer ID %d", newTimerID, oldTimerID)
	}
	if got := c.m.sync.NextDirectSendSeq(); got < 11 {
		t.Fatalf("NextDirectSendSeq = %d, want >= 11", got)
	}
	tc := c.m.sync.TransportCounters()
	if tc.NextAgreeOp < 12 || tc.NextSignOp < 13 || tc.NextPCID < 14 || tc.NextTicketID < 15 || tc.NextRound < 16 {
		t.Fatalf("transport counters not preserved: %+v", tc)
	}
	if c.m.nextScheduleCacheOpID < 17 {
		t.Fatalf("nextScheduleCacheOpID = %d, want >= 17", c.m.nextScheduleCacheOpID)
	}
	if newAttOpID := c.m.ensureAttachments().allocOpID(); newAttOpID <= oldAttOpID {
		t.Fatalf("new attachment op ID %d <= old %d", newAttOpID, oldAttOpID)
	}
	if newSFOpID := c.m.ensureSharedFiles().allocOpID(); newSFOpID <= oldSFOpID {
		t.Fatalf("new shared-file op ID %d <= old %d", newSFOpID, oldSFOpID)
	}
	extraB := c.m.ensureSettings()
	if extraB.NextPushApplyOpID < 18 || extraB.NextDirectPrefOpID < 19 {
		t.Fatalf("settings op IDs not preserved: push=%d directPref=%d", extraB.NextPushApplyOpID, extraB.NextDirectPrefOpID)
	}

	// Late shell callbacks carrying Account A's IDs must not collide with Account B's state.
	c.Dispatch(&corev1.Event{
		NowMs: 30_600,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: oldTimerID, Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: "acct-b-timer"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 30_610,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftStorageWriteResult{
			DraftStorageWriteResult: &corev1.DraftStorageWriteResultEvent{OpId: oldAttOpID, Ok: false},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 30_620,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
			DirectDcSendResult: &corev1.DirectDcSendResultEvent{PcId: 14, SendId: 11, Ok: false},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 30_630,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcClosed{
			DirectPcClosed: &corev1.DirectPcClosedEvent{PcId: 14, Reason: "stale-acct-a"},
		}}},
	})
	if mustViewAppRoot(t, c).Stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING {
		t.Fatalf("late Account A shell callbacks corrupted Account B stage: %v", mustViewAppRoot(t, c).Stage)
	}

	// Second reset must preserve counters even when Account B never touched attachments/sharedFiles/settings.
	c.Dispatch(&corev1.Event{
		NowMs:  30_700,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{ExternalLogout: &corev1.ExternalLogoutEvent{}}}},
	})
	if c.m.ensureAttachments().allocOpID() <= oldAttOpID+1 {
		t.Fatal("attachment op ID regressed across consecutive resets")
	}
	if c.m.ensureSharedFiles().allocOpID() <= oldSFOpID+1 {
		t.Fatal("shared-file op ID regressed across consecutive resets")
	}
	if extraC := c.m.ensureSettings(); extraC.NextPushApplyOpID < 18 || extraC.NextDirectPrefOpID < 19 {
		t.Fatalf("settings op IDs regressed across consecutive resets: push=%d directPref=%d", extraC.NextPushApplyOpID, extraC.NextDirectPrefOpID)
	}
}

func TestDevicesScreenReportsDirectReadyMachines(t *testing.T) {
	c := New()
	c.Dispatch(&corev1.Event{
		NowMs: 10_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-a",
					AuthorityDeviceId: "dev-a",
					TrustedMachineIds: []string{"m-direct", "m-relay"},
					TrustedClientIds:  []string{"dev-a"},
				},
				Machines: []*corev1.DemoMachine{
					{MachineId: "m-direct", Online: true, RawMeta: testrelay.MustRaw(&v1.MachineMeta{Hostname: "Direct-Mac"})},
					{MachineId: "m-relay", Online: true, RawMeta: testrelay.MustRaw(&v1.MachineMeta{Hostname: "Relay-Mac"})},
				},
				DirectReports: []*corev1.DemoDirectReport{
					{
						MachineId: "m-direct",
						Enabled:   true,
						Report: &corev1.DirectRouteReport{
							State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
							ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
						},
					},
				},
			},
		}}},
	})
	dv, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Devices{Devices: &corev1.DevicesScreenRequest{}}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, m := range dv.GetDevices().GetComputers() {
		got[m.GetMachineId()] = m.GetDirectReady()
	}
	if !got["m-direct"] {
		t.Fatalf("expected m-direct DirectReady=true on Devices screen, got %+v", got)
	}
	if got["m-relay"] {
		t.Fatalf("expected m-relay DirectReady=false on Devices screen, got %+v", got)
	}
}

func TestPendingOpDiscardMatrixAndWorkflowConsistency(t *testing.T) {
	// Cross-verify EvaluatePendingOpDiscard against the REAL security.Engine discardPendingTask:
	// for every pending op shape, canDiscard == true iff workflow accepts discard (with flag=requiresConfirm),
	// and when requiresConfirm && Signed && CodeSaved, flag=false is rejected while flag=true succeeds.
	cases := []struct {
		name             string
		persisted        security.PersistedOperation
		wantDiscard      bool
		wantConfirm      bool
		wantDiscardLabel string
		rejectNoAck      bool
	}{
		{
			name:             "offer_prepared_unsigned_requires_confirm",
			persisted:        security.PersistedOperation{ID: "op-1", Revision: 1, Kind: security.PendingOpKindOffer, Phase: security.PendingOpPhasePrepared},
			wantDiscard:      true,
			wantConfirm:      true,
			wantDiscardLabel: text.KeySecurityAbandonThisSuccessionPreparationSecurity,
		},
		{
			name:             "offer_prepared_signed_and_saved_requires_confirm",
			persisted:        security.PersistedOperation{ID: "op-2", Revision: 1, Kind: security.PendingOpKindOffer, Phase: security.PendingOpPhasePrepared, Signed: []byte{1}, CodeSaved: true},
			wantDiscard:      true,
			wantConfirm:      true,
			wantDiscardLabel: text.KeySecurityAbandonThisSuccessionPreparationSecurity,
			rejectNoAck:      true,
		},
		{
			name:        "offer_published_not_discardable",
			persisted:   security.PersistedOperation{ID: "op-3", Revision: 1, Kind: security.PendingOpKindOffer, Phase: security.PendingOpPhasePublished, Signed: []byte{1}, CodeSaved: true},
			wantDiscard: false,
			wantConfirm: false,
		},
		{
			name:             "recovery_rotation_prepared_unsigned_unsaved_discardable",
			persisted:        security.PersistedOperation{ID: "op-4", Revision: 1, Kind: security.PendingOpKindState, Action: security.PendingOpActionRecovery, Phase: security.PendingOpPhasePrepared},
			wantDiscard:      true,
			wantConfirm:      false,
			wantDiscardLabel: text.KeySecurityAbandonUnpublishedRecoveryCode,
		},
		{
			name:        "recovery_rotation_prepared_code_saved_not_discardable",
			persisted:   security.PersistedOperation{ID: "op-5", Revision: 1, Kind: security.PendingOpKindState, Action: security.PendingOpActionRecovery, Phase: security.PendingOpPhasePrepared, CodeSaved: true},
			wantDiscard: false,
			wantConfirm: false,
		},
		{
			name:        "recovery_rotation_prepared_signed_not_discardable",
			persisted:   security.PersistedOperation{ID: "op-6", Revision: 1, Kind: security.PendingOpKindState, Action: security.PendingOpActionRecovery, Phase: security.PendingOpPhasePrepared, Signed: []byte{1}},
			wantDiscard: false,
			wantConfirm: false,
		},
		{
			name:             "state_change_prepared_unsigned_discardable",
			persisted:        security.PersistedOperation{ID: "op-7", Revision: 1, Kind: security.PendingOpKindState, Action: security.PendingOpActionRemove, Phase: security.PendingOpPhasePrepared},
			wantDiscard:      true,
			wantConfirm:      false,
			wantDiscardLabel: text.KeySecurityAbandonUnsignedOperation,
		},
		{
			name:        "state_change_published_not_discardable",
			persisted:   security.PersistedOperation{ID: "op-8", Revision: 1, Kind: security.PendingOpKindState, Action: security.PendingOpActionRemove, Phase: security.PendingOpPhasePublished},
			wantDiscard: false,
			wantConfirm: false,
		},
		{
			name:        "signed_state_change_with_delivery_not_discardable",
			persisted:   security.PersistedOperation{ID: "op-9", Revision: 1, Kind: security.PendingOpKindState, Action: security.PendingOpActionPair, Phase: security.PendingOpPhasePrepared, Signed: []byte{1}, Delivery: []byte{1}},
			wantDiscard: false,
			wantConfirm: false,
		},
		{
			name:        "lease_prepared_not_discardable",
			persisted:   security.PersistedOperation{ID: "op-10", Revision: 1, Kind: security.PendingOpKindLease, Phase: security.PendingOpPhasePrepared},
			wantDiscard: false,
			wantConfirm: false,
		},
		{
			name:        "delete_records_prepared_not_discardable",
			persisted:   security.PersistedOperation{ID: "op-11", Revision: 1, Kind: security.PendingOpKindDeleteRecords, Phase: security.PendingOpPhasePrepared},
			wantDiscard: false,
			wantConfirm: false,
		},
	}

	tryDiscard := func(t *testing.T, recBytes, devEdPub, devXPub, opBytes []byte, ack bool) (*corev1.SecurityWorkflowStatus, bool) {
		t.Helper()
		c := New()
		initBatch := c.Dispatch(&corev1.Event{
			NowMs:  10_000,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{ClientInit: &corev1.ClientInitEvent{UiLocale: "en", Platform: "web", InlineCrypto: true, Foreground: true, NetworkAvailable: true}}}},
		})
		bootEff := findStorageEffect(initBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		c.Dispatch(&corev1.Event{
			NowMs: 10_010,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId: bootEff.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
				Entries: []*corev1.SecurityStorageEntry{
					{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes},
					{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_OPERATION, Key: "pending", Revision: "1", Data: opBytes},
				},
			}}}},
		})
		st := c.m.sync.SecurityEngine().BuildWorkflowStatus()
		eng := c.m.sync.SecurityEngine()
		effs := eng.RunWorkflow(10_020, security.WorkflowRequest{
			ID:           42,
			Kind:         security.WorkflowDiscardPendingOp,
			AckPublished: ack,
		}, nil)
		for _, eff := range effs {
			if se := eff.GetSecurity().GetSecurityStorage(); se != nil && se.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_DELETE_CAS && se.Bucket == corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_OPERATION {
				return st, true
			}
		}
		if res, ok := eng.TakeWorkflowResult(42); ok {
			return st, res.Ok
		}
		return st, false
	}

	cBase := New()
	recBytes, devEdPub, devXPub, _, deviceID := bootstrapCoreToReady(t, cBase, "https://ra.example.com", "en", 9_000)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			op := tc.persisted
			op.Server, op.MemberID = "https://ra.example.com", deviceID
			opBytes, err := op.Encode()
			if err != nil {
				t.Fatalf("encode op: %v", err)
			}
			st, acceptedWithAck := tryDiscard(t, recBytes, devEdPub, devXPub, opBytes, tc.wantConfirm)
			if st == nil || st.PendingOp == nil {
				t.Fatalf("expected PendingOp in engine status, got %+v", st)
			}
			canDiscard, reqConfirm := screens.EvaluatePendingOpDiscard(st.PendingOp)
			if canDiscard != tc.wantDiscard || reqConfirm != tc.wantConfirm {
				t.Errorf("EvaluatePendingOpDiscard = (%v, %v), want (%v, %v)", canDiscard, reqConfirm, tc.wantDiscard, tc.wantConfirm)
			}
			if acceptedWithAck != canDiscard {
				t.Errorf("workflow discardPendingTask(ack=%v) accepted=%v, diverges from EvaluatePendingOpDiscard canDiscard=%v", tc.wantConfirm, acceptedWithAck, canDiscard)
			}
			if !canDiscard {
				// Confirm even flag=true is rejected by workflow when EvaluatePendingOpDiscard says false.
				if _, acceptedForced := tryDiscard(t, recBytes, devEdPub, devXPub, opBytes, true); acceptedForced {
					t.Errorf("workflow unexpectedly accepted discard with ack=true when EvaluatePendingOpDiscard=false")
				}
			}
			if tc.rejectNoAck {
				if _, acceptedNoAck := tryDiscard(t, recBytes, devEdPub, devXPub, opBytes, false); acceptedNoAck {
					t.Errorf("workflow must reject signed+saved offer discard when ack=false")
				}
			}
			vm := screens.BuildAccountSecurity(&screens.SecurityUIState{Status: st}, screens.SecurityViewContext{SyncLoaded: true, SyncIsManager: true})
			p := vm.GetPendingOp()
			if p.GetShowDiscard() != tc.wantDiscard || p.GetDiscardEnabled() != tc.wantDiscard || p.GetDiscardRequiresConfirm() != tc.wantConfirm {
				t.Errorf("BuildAccountSecurity.PendingOp = (show=%v enabled=%v confirm=%v), want (%v, %v, %v)",
					p.GetShowDiscard(), p.GetDiscardEnabled(), p.GetDiscardRequiresConfirm(), tc.wantDiscard, tc.wantDiscard, tc.wantConfirm)
			}
			if p.GetDiscardLabel().GetKey() != tc.wantDiscardLabel {
				t.Errorf("DiscardLabel.Key = %q, want %q", p.GetDiscardLabel().GetKey(), tc.wantDiscardLabel)
			}
			if tc.wantConfirm {
				if p.GetDiscardConfirmTitle().GetKey() != text.KeySecurityAbandonThisSuccessionPreparation ||
					p.GetDiscardConfirmBody().GetKey() != text.KeySecurityThePublicKeyMayAlreadyBePublishedAbandoningOnly ||
					p.GetDiscardConfirmOk().GetKey() != text.KeyNewSessionAndroidAbandon {
					t.Errorf("unexpected confirm dialog copy: %+v", p)
				}
			}
			if p.GetDescription().GetKey() != text.KeySecurityTheSecurityOperationSOutcomeIsUnverifiedContinueThe ||
				p.GetContinueLabel().GetKey() != text.KeySecurityVerifyAndContinue || !p.GetCanContinue() {
				t.Errorf("unexpected pending op intro/continue fields: %+v", p)
			}
			busyVM := screens.BuildAccountSecurity(&screens.SecurityUIState{Status: st, SecBusy: true}, screens.SecurityViewContext{SyncLoaded: true, SyncIsManager: true})
			bp := busyVM.GetPendingOp()
			if bp.GetShowDiscard() != tc.wantDiscard || bp.GetDiscardEnabled() || bp.GetCanContinue() {
				t.Errorf("busy PendingOp = (show=%v enabled=%v canContinue=%v), want (show=%v, false, false)",
					bp.GetShowDiscard(), bp.GetDiscardEnabled(), bp.GetCanContinue(), tc.wantDiscard)
			}
		})
	}
}

func TestAccountSecurityOverviewBannersPriority(t *testing.T) {
	type wantBanner struct {
		tone        corev1.SecurityBannerTone
		textKey     string
		action      corev1.AccountSecurityBannerAction
		actionLabel string
	}
	cases := []struct {
		name               string
		isManager          bool
		connecting         bool
		status             *corev1.SecurityWorkflowStatus
		wantBanners        []wantBanner
		wantRotationNotice string
	}{
		{
			name:      "manager_all_banners_strict_priority_takeover_supersedes_stale",
			isManager: true,
			status: &corev1.SecurityWorkflowStatus{
				IsAuthority:               true,
				RecoveryPending:           true,
				RecoveryReadyMs:           1_791_078_060_000,
				RecoveryStatusStale:       true,
				TakingOver:                true,
				NeedsRecoveryCodeRotation: true,
				PendingRemoveNotice:       text.Msg(text.KeySecurityUnfinishedSecurityOperation),
				ErrorText:                 text.Plain("auth err"),
			},
			wantBanners: []wantBanner{
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, text.KeySecuritySomeoneIsRequestingManagementTakeoverWithARecoveryCode, corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_OPEN_ROTATE_RECOVERY, text.KeySecurityReject},
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, text.KeySecurityCompletingTakeoverKeepThisPageInTheForegroundAnd, corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_NONE, ""},
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, text.KeySecurityTheNewRecoveryCodeBackupIsUnconfirmedReplaceThe, corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_OPEN_ROTATE_RECOVERY, text.KeySecurityRecoveryCode},
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, text.KeySecurityUnfinishedSecurityOperation, corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_RETRY_PENDING_REMOVE, text.KeyCommonRetry},
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_ERROR, "", corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_NONE, ""},
			},
			wantRotationNotice: text.KeySecuritySomeoneIsRequestingManagementTakeoverWithARecoveryCode,
		},
		{
			name:      "manager_stale_without_takeover_is_top_banner_and_rotation_notice",
			isManager: true,
			status: &corev1.SecurityWorkflowStatus{
				IsAuthority:         true,
				RecoveryStatusStale: true,
				TakingOver:          true,
			},
			wantBanners: []wantBanner{
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, text.KeySecuritySecurityStateMayBeOutOfDateConnectAnd, corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_NONE, ""},
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, text.KeySecurityCompletingTakeoverKeepThisPageInTheForegroundAnd, corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_NONE, ""},
			},
			wantRotationNotice: text.KeySecuritySecurityStateMayBeOutOfDateConnectAnd,
		},
		{
			name:       "manager_stale_while_connecting_says_nothing_yet",
			isManager:  true,
			connecting: true,
			status:     &corev1.SecurityWorkflowStatus{IsAuthority: true, RecoveryStatusStale: true},
		},
		{
			name:      "member_hides_stale_and_veto_action_keeps_taking_over",
			isManager: false,
			status: &corev1.SecurityWorkflowStatus{
				IsAuthority:               false,
				RecoveryPending:           true,
				RecoveryReadyMs:           1_791_078_060_000,
				RecoveryStatusStale:       true,
				TakingOver:                true,
				NeedsRecoveryCodeRotation: true,
			},
			wantBanners: []wantBanner{
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, text.KeySettingsRecoveryWaitingBanner, corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_NONE, ""},
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, text.KeySecurityCompletingTakeoverKeepThisPageInTheForegroundAnd, corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_NONE, ""},
				{corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN, text.KeySecurityTheNewRecoveryCodeBackupIsUnconfirmedReplaceThe, corev1.AccountSecurityBannerAction_ACCOUNT_SECURITY_BANNER_ACTION_NONE, ""},
			},
			wantRotationNotice: "",
		},
		{
			name:      "member_stale_alone_produces_no_banner",
			isManager: false,
			status: &corev1.SecurityWorkflowStatus{
				IsAuthority:         false,
				RecoveryStatusStale: true,
			},
			wantBanners:        nil,
			wantRotationNotice: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vm := screens.BuildAccountSecurity(
				&screens.SecurityUIState{Status: tc.status},
				screens.SecurityViewContext{SyncLoaded: true, SyncIsManager: tc.isManager, Connecting: tc.connecting},
			)
			if len(vm.OverviewBanners) != len(tc.wantBanners) {
				t.Fatalf("overview_banners len = %d, want %d (%+v)", len(vm.OverviewBanners), len(tc.wantBanners), vm.OverviewBanners)
			}
			for i, want := range tc.wantBanners {
				got := vm.OverviewBanners[i]
				if got.GetTone() != want.tone || got.GetText().GetKey() != want.textKey ||
					got.GetAction() != want.action || got.GetActionLabel().GetKey() != want.actionLabel {
					t.Errorf("banner[%d] = (tone=%v key=%q action=%v label=%q), want (%v %q %v %q)",
						i, got.GetTone(), got.GetText().GetKey(), got.GetAction(), got.GetActionLabel().GetKey(),
						want.tone, want.textKey, want.action, want.actionLabel)
				}
			}
			if vm.GetRotationNotice().GetKey() != tc.wantRotationNotice {
				t.Errorf("rotation_notice key = %q, want %q", vm.GetRotationNotice().GetKey(), tc.wantRotationNotice)
			}
		})
	}
}

func TestSessionStreamingDoesNotRenderSecurityScreens(t *testing.T) {
	c := New()
	defer c.Close()
	nowMs := int64(1_791_078_060_000)
	fx := testrelay.New(t, nowMs)
	fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, nowMs)
	c.m.sync.SecurityEngine().SetAuthToken("tok-stream", nowMs+7*86_400_000)
	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 10,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}},
	})
	legID := testrelay.FindOpenStreamLeg(startBatch.Effects)
	readyBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 20,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs + 20}}}},
	})
	ops := testrelay.MustFindRefreshOps(t, readyBatch.Effects)
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 30,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: ops.Machines, ResponseBytes: testrelay.MarshalListMachinesResp([]*v1.Machine{fx.MachineWire(fx.M1, true, 0, &v1.MachineMeta{Hostname: "Mac"})}),
		}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 30,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: ops.Sessions, ResponseBytes: testrelay.MarshalListSessionsResp([]*v1.RemoteSession{fx.SessionWire("s-1", fx.M1, 0, 0, 0, &v1.Session{Id: "s-1", Cwd: "/tmp/proj", Agent: v1.Agent_AGENT_CLAUDE, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}, nil)}, nil),
		}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 30,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: ops.Devices, ResponseBytes: testrelay.MarshalListDevicesResp(nil),
		}}}},
	})
	sc := c.m.ensureSec()
	sc.ui.Initialized = true
	sc.ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_READY
	sc.ui.AddOpen = true
	sc.dirty = securityDirtyFlags{}

	c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-1", Watched: true}}}},
	})
	// Deliver real streaming EventsAppended frames (UserMessage + AgentMessage) and verify Session renders while security screens do NOT.
	batch := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 200,
		Domain: testrelay.EventsAppendedFrame(legID, "s-1",
			fx.StoredEventWire("s-1", 1, &v1.Event{Seq: 1, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hello"}}}),
			fx.StoredEventWire("s-1", 2, &v1.Event{Seq: 2, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "hi"}}}),
		),
	})
	sawSessionRender := false
	for _, eff := range batch.Effects {
		if r := eff.GetLifecycle().GetRender(); r != nil {
			for _, target := range r.Screens {
				if target == corev1.ScreenTarget_SCREEN_TARGET_SESSION {
					sawSessionRender = true
				}
				if target == corev1.ScreenTarget_SCREEN_TARGET_APP_ROOT ||
					target == corev1.ScreenTarget_SCREEN_TARGET_ONBOARDING ||
					target == corev1.ScreenTarget_SCREEN_TARGET_ACCOUNT_SECURITY ||
					target == corev1.ScreenTarget_SCREEN_TARGET_HANDOFF ||
					target == corev1.ScreenTarget_SCREEN_TARGET_ADD_DEVICE ||
					target == corev1.ScreenTarget_SCREEN_TARGET_EXIT_CONFIRM {
					t.Fatalf("session EventsAppended stream frame must not dirty security screen %v", target)
				}
			}
		}
	}
	if !sawSessionRender {
		t.Fatalf("expected EventsAppended stream frame to render SCREEN_TARGET_SESSION")
	}
}

func TestExitPushUnregisterTimeoutLateSyncNowDiscarded(t *testing.T) {
	c := New()
	recBytes, devEdPub, devXPub, _, _ := bootstrapCoreToReady(t, c, "https://acct-a.example.com", "en", 40_000)
	c.clientCfg.exitPushUnregisterMode = corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_WEB_PUSH
	// Ensure no cached auth token so exit triggers best-effort SyncNow bounded by the 3s exit timer.
	if tok := c.m.sync.SecurityEngine().CachedAuthToken(); tok != "" {
		t.Fatalf("expected empty initial cached token, got %q", tok)
	}
	// Request exit -> CheckExitAdvice -> Confirm exit.
	reqBatch := c.Dispatch(&corev1.Event{
		NowMs:  40_100,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{ExitRequest: &corev1.ExitRequestAction{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT}}}},
	})
	advBoot := findStorageEffect(reqBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	c.Dispatch(&corev1.Event{
		NowMs: 40_110,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId: advBoot.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
			Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
		}}}},
	})
	confBatch := c.Dispatch(&corev1.Event{
		NowMs:  40_200,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: true}}}},
	})
	advBoot2 := findStorageEffect(confBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	execBatch := c.Dispatch(&corev1.Event{
		NowMs: 40_210,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId: advBoot2.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
			Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
		}}}},
	})

	// Capture the 3s timer and the in-flight GET_CHALLENGE RPC from SyncNow (after warmTokenTask checks storage).
	var timerEff *corev1.ScheduleTimerEffect
	var chalOpID uint64
	for _, eff := range execBatch.Effects {
		if te := eff.GetLifecycle().GetScheduleTimer(); te != nil && te.Key == exitPushUnregisterTimerKey {
			timerEff = te
		}
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
			chalOpID = rpc.OpId
		}
	}
	if chalOpID == 0 {
		if warm := findStorageEffect(execBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP); warm != nil {
			bWarm := c.Dispatch(&corev1.Event{
				NowMs:  40_220,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: warm.OpId}}}},
			})
			for _, eff := range bWarm.Effects {
				if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
					chalOpID = rpc.OpId
				}
			}
		}
	}
	if timerEff == nil || chalOpID == 0 {
		t.Fatalf("expected 3s exit timer and GET_CHALLENGE RPC, got timer=%v chalOpID=%d", timerEff, chalOpID)
	}

	// Advance GET_CHALLENGE -> SIGN -> in-flight LOGIN before the 3s timeout fires.
	chalBytes, _ := proto.Marshal(&v1.GetChallengeResponse{Challenge: []byte("late-challenge-1234567890")})
	signBatch := c.Dispatch(&corev1.Event{
		NowMs: 40_250,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: chalOpID, ResponseBytes: chalBytes,
		}}}},
	})
	var signOpID uint64
	for _, eff := range signBatch.Effects {
		if sig := eff.GetSecurity().GetSecurityKeySign(); sig != nil {
			signOpID = sig.OpId
		}
	}
	if signOpID == 0 {
		t.Fatalf("expected SecurityKeySignEffect after GET_CHALLENGE")
	}
	loginReqBatch := c.Dispatch(&corev1.Event{
		NowMs: 40_260,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
			OpId: signOpID, Signature: make([]byte, ed25519.SignatureSize),
		}}}},
	})
	var loginOpID uint64
	for _, eff := range loginReqBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN {
			loginOpID = rpc.OpId
		}
	}
	if loginOpID == 0 {
		t.Fatalf("expected in-flight RELAY_RPC_METHOD_LOGIN before timeout")
	}

	// Advance past 3s timeout BEFORE LOGIN returns -> Core invalidates account auth and runs ClearSecurity.
	timeoutBatch := c.Dispatch(&corev1.Event{
		NowMs: 43_210,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{
			TimerId: timerEff.TimerId, Kind: timerEff.Kind, Key: timerEff.Key,
		}}}},
	})
	clearEff := findStorageEffect(timeoutBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL)
	if clearEff == nil {
		t.Fatalf("expected SECURITY_STORAGE_OP_CLEAR_ALL after 3s timeout")
	}

	// Complete ClearSecurity storage op.
	c.Dispatch(&corev1.Event{
		NowMs:  43_220,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: clearEff.OpId}}}},
	})

	// Now deliver the LATE LOGIN response carrying a valid old-account token!
	loginRespBytes, _ := proto.Marshal(&v1.LoginResponse{Token: "stale-old-account-token", ExpiresMs: 99_999_999})
	lateBatch := c.Dispatch(&corev1.Event{
		NowMs: 43_250,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: loginOpID, ResponseBytes: loginRespBytes,
		}}}},
	})
	for _, eff := range lateBatch.Effects {
		if tu := eff.GetSecurity().GetSecurityTokenUpdated(); tu != nil && tu.Token != "" {
			t.Fatalf("late SyncNow LOGIN after exit timeout must NOT emit non-empty SecurityTokenUpdated: %+v", tu)
		}
		if se := eff.GetSecurity().GetSecurityStorage(); se != nil {
			t.Fatalf("late SyncNow LOGIN after exit timeout must NOT touch storage: %+v", se)
		}
		if u := eff.GetSecurity().GetUnregisterPushOnExit(); u != nil {
			t.Fatalf("late SyncNow LOGIN after exit timeout must NOT emit UnregisterPushOnExit: %+v", u)
		}
	}
	if tok := c.m.sync.SecurityEngine().CachedAuthToken(); tok != "" {
		t.Fatalf("late SyncNow LOGIN must NOT repopulate CachedAuthToken, got %q", tok)
	}
}

func TestCheckExitAdviceDoesNotMutateEngineState(t *testing.T) {
	c := New()
	recBytes, devEdPub, devXPub, _, deviceID := bootstrapCoreToReady(t, c, "https://acct-a.example.com", "en", 50_000)
	before := c.m.sync.SecurityEngine().BuildWorkflowStatus()
	if before.PendingOp != nil {
		t.Fatalf("expected clean initial PendingOp=nil, got %+v", before.PendingOp)
	}

	// Request exit; respond to CheckExitAdvice READ_BOOTSTRAP with storage containing a pending op.
	reqBatch := c.Dispatch(&corev1.Event{
		NowMs:  50_100,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{ExitRequest: &corev1.ExitRequestAction{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT}}}},
	})
	advBoot := findStorageEffect(reqBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if advBoot == nil {
		t.Fatal("expected READ_BOOTSTRAP for CheckExitAdvice")
	}
	opBytes, err := (&security.PersistedOperation{
		ID: "ext-op", Revision: 1, Kind: security.PendingOpKindState, Action: security.PendingOpActionRemove,
		Phase: security.PendingOpPhasePrepared, Server: "https://acct-a.example.com", MemberID: deviceID,
	}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	c.Dispatch(&corev1.Event{
		NowMs: 50_110,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId: advBoot.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
			Entries: []*corev1.SecurityStorageEntry{
				{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes},
				{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_OPERATION, Key: "pending", Revision: "1", Data: opBytes},
			},
		}}}},
	})
	if ex := mustViewExitConfirm(t, c); ex.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM {
		t.Fatalf("expected AWAITING_CONFIRM, got %v", ex.Step)
	}
	// Cancel exit and confirm Engine state was NOT overwritten by CheckExitAdvice!
	c.Dispatch(&corev1.Event{
		NowMs:  50_120,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: false}}}},
	})
	after := c.m.sync.SecurityEngine().BuildWorkflowStatus()
	if after.PendingOp != nil {
		t.Fatalf("CheckExitAdvice must NOT mutate Engine pendingOp after canceling exit; got %+v", after.PendingOp)
	}
	if after.IsAuthority != before.IsAuthority || after.DeviceId != before.DeviceId || after.Server != before.Server {
		t.Fatalf("CheckExitAdvice mutated Engine status: before=%+v after=%+v", before, after)
	}
}

func TestEnterReadyAccountAdoptedOnlyEmitsSecurityStatusChanged(t *testing.T) {
	c := New()
	prev, stepCtx := c.m.sync.BeginStep()
	out := c.enterReadyAccount(stepCtx, nil, &security.AccountAdopted{
		Server:                "https://adopted.example.com",
		DeviceId:              "dev-adopted",
		AccountId:             "acct-adopted",
		NeedsRecoveryRotation: true,
	})
	c.m.sync.EndStep(prev, stepCtx)

	statusIdx, runtimeIdx := -1, -1
	for i, eff := range out {
		if sc := eff.GetSecurity().GetSecurityStatusChanged(); sc != nil && sc.Status != nil {
			statusIdx = i
			if sc.Status.Server != "https://adopted.example.com" || sc.Status.DeviceId != "dev-adopted" || sc.Status.AccountId != "acct-adopted" {
				t.Fatalf("unexpected SecurityStatusChanged payload: %+v", sc.Status)
			}
		}
		if rc := eff.GetSecurity().GetAccountRuntimeChanged(); rc != nil && rc.Active {
			runtimeIdx = i
		}
	}
	if statusIdx < 0 || runtimeIdx < 0 || statusIdx >= runtimeIdx {
		t.Fatalf("expected SecurityStatusChanged before AccountRuntimeChanged when st==nil && adopted!=nil; statusIdx=%d runtimeIdx=%d", statusIdx, runtimeIdx)
	}
}

func TestAccountSecurityAndHandoffAndAddDeviceViewModels(t *testing.T) {
	c := New()
	recBytes, devEdPub, devXPub, _, deviceID := bootstrapCoreToReady(t, c, "https://ra.example.com", "en", 5_000)
	// Produce a real persisted recovery-rotation op with the actual workflow Action constant ("recovery").
	rotOpData, err := (&security.PersistedOperation{
		ID:       "rot-op-1",
		Kind:     security.PendingOpKindState,
		Action:   security.PendingOpActionRecovery,
		Phase:    security.PendingOpPhasePrepared,
		Server:   "https://ra.example.com",
		MemberID: deviceID,
		Revision: 1,
	}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	// Reload via real bootstrap storage so security.Engine builds the genuine SecurityPendingOpSummary!
	reBoot := c.Dispatch(&corev1.Event{
		NowMs:  5_050,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AppRootRetryBootstrap{AppRootRetryBootstrap: &corev1.AppRootRetryBootstrapAction{}}}},
	})
	bootEff := findStorageEffect(reBoot, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	c.Dispatch(&corev1.Event{
		NowMs: 5_060,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:        bootEff.OpId,
				HasDeviceEd: true,
				DeviceEdPub: devEdPub,
				HasDeviceX:  true,
				DeviceXPub:  devXPub,
				Entries: []*corev1.SecurityStorageEntry{
					{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes},
					{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_OPERATION, Key: "pending", Revision: "1", Data: rotOpData},
				},
			},
		}}},
	})

	secVM := mustViewAccountSecurity(t, c)
	if !secVM.IsManager || !secVM.HasPendingOp {
		t.Fatalf("unexpected AccountSecurityVM: %+v", secVM)
	}
	pop := secVM.GetPendingOp()
	if !pop.GetShowDiscard() || !pop.GetDiscardEnabled() || pop.GetDiscardRequiresConfirm() ||
		pop.GetDiscardLabel().GetKey() != text.KeySecurityAbandonUnpublishedRecoveryCode {
		t.Fatalf("unsigned rotation must be directly discardable with recovery-code label: %+v", pop)
	}

	// Renew lease while pending op exists must surface structured error banner immediately.
	c.Dispatch(&corev1.Event{
		NowMs: 5100,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountSecurityAction{
			AccountSecurityAction: &corev1.AccountSecurityAction{
				Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_RENEW_LEASE,
			},
		}}},
	})
	secVM2 := mustViewAccountSecurity(t, c)
	if secVM2.ErrorBanner == nil || secVM2.ErrorBanner.Text.GetKey() != text.KeySecurityFinishTheCurrentSecurityOperationBeforeRenewing {
		t.Fatalf("expected finish-current-op error banner, got %+v", secVM2.ErrorBanner)
	}

	// Closing AccountSecurity clears any in-memory prepared rotation code.
	sc := c.m.ensureSec()
	sc.ui.SecRotationCode = "TEMP-RECOVERY-CODE"
	sc.ui.SecRotationCodeSaved = true
	c.Dispatch(&corev1.Event{
		NowMs:  5150,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountSecurityClose{AccountSecurityClose: &corev1.AccountSecurityCloseAction{}}}},
	})
	if mustViewAccountSecurity(t, c).PreparedCode != "" {
		t.Fatal("AccountSecurityClose must clear plaintext prepared recovery code from Core memory")
	}

	// Handoff: CONFIRM_TRANSFER without prior REQUEST_TRANSFER must be ignored by Core.
	sc.ui.Status.PendingOp = nil
	sc.ui.HandoffCandidates = []*security.HandoffCandidate{{DeviceId: "client-2", DisplayName: "Pixel 9"}}
	c.Dispatch(&corev1.Event{
		NowMs: 5180,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_HandoffAction{
			HandoffAction: &corev1.HandoffAction{
				Kind:           corev1.HandoffActionKind_HANDOFF_ACTION_KIND_CONFIRM_TRANSFER,
				TargetDeviceId: "client-2",
			},
		}}},
	})
	if mustViewHandoff(t, c).Busy {
		t.Fatal("CONFIRM_TRANSFER without prior REQUEST_TRANSFER must be rejected by Core")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 5200,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_HandoffAction{
			HandoffAction: &corev1.HandoffAction{
				Kind:           corev1.HandoffActionKind_HANDOFF_ACTION_KIND_REQUEST_TRANSFER,
				TargetDeviceId: "client-2",
			},
		}}},
	})
	hVM := mustViewHandoff(t, c)
	if hVM.Role != corev1.HandoffRole_HANDOFF_ROLE_OUTGOING_MANAGER || hVM.ConfirmingTargetId != "client-2" || hVM.ConfirmDialogBody == nil {
		t.Fatalf("unexpected HandoffVM: %+v", hVM)
	}

	// AddDevice: WAITING_JOINER rejects SET_SAS_CONFIRMED; entering COMPARE_SAS clears SAS confirmed;
	// joiner metadata recomputes default candidate selection until user manually toggles.
	sc.ui.AddOpen = true
	sc.ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_WAITING_JOINER
	sc.ui.AddPairingID = "pair-1"
	c.Dispatch(&corev1.Event{
		NowMs: 5250,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AddDeviceAction{
			AddDeviceAction: &corev1.AddDeviceAction{
				Kind: corev1.AddDeviceActionKind_ADD_DEVICE_ACTION_KIND_SET_SAS_CONFIRMED,
				Flag: true,
			},
		}}},
	})
	if mustViewAddDevice(t, c).SasConfirmedChecked {
		t.Fatal("WAITING_JOINER must reject SET_SAS_CONFIRMED")
	}
	c.OnSecurityPollUpdate(security.PollUpdate{
		Kind:      security.PollInitiatorJoined,
		PairingID: "pair-1",
		Pairing: &corev1.SecurityPairingInfo{
			PairingId:  "pair-1",
			Joined:     true,
			SasEmoji:   []string{"🦊", "🐳", "🌿", "⭐"},
			JoinerKind: v1.DeviceKind_DEVICE_KIND_CLIENT,
			ReplacementCandidates: []*corev1.SecurityPairingReplacementCandidate{{
				DeviceId:        "old-client-1",
				DisplayName:     "Old Chrome",
				DefaultSelected: false,
			}},
		},
	})
	// Metadata arrives while user has NOT manually toggled -> default selection updates to true!
	c.OnSecurityPollUpdate(security.PollUpdate{
		Kind:      security.PollInitiatorJoinerMeta,
		PairingID: "pair-1",
		MetaDone:  true,
		Pairing: &corev1.SecurityPairingInfo{
			PairingId:  "pair-1",
			Joined:     true,
			SasEmoji:   []string{"🦊", "🐳", "🌿", "⭐"},
			JoinerKind: v1.DeviceKind_DEVICE_KIND_CLIENT,
			ReplacementCandidates: []*corev1.SecurityPairingReplacementCandidate{{
				DeviceId:        "old-client-1",
				DisplayName:     "Old Chrome",
				DefaultSelected: true,
			}},
		},
	})
	addVM := mustViewAddDevice(t, c)
	if addVM.Step != corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS || len(addVM.SasEmoji) != 4 || addVM.SasConfirmedChecked {
		t.Fatalf("unexpected AddDeviceVM after joiner poll: %+v", addVM)
	}
	if len(addVM.ReplacementCandidates) != 1 || !addVM.ReplacementCandidates[0].Selected {
		t.Fatalf("expected default-selected candidate to recompute on joiner meta, got %+v", addVM.ReplacementCandidates)
	}
	if addVM.CanApprove {
		t.Fatal("CanApprove must be false until SAS confirmed checkbox is checked")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 5300,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AddDeviceAction{
			AddDeviceAction: &corev1.AddDeviceAction{
				Kind: corev1.AddDeviceActionKind_ADD_DEVICE_ACTION_KIND_SET_SAS_CONFIRMED,
				Flag: true,
			},
		}}},
	})
	if !mustViewAddDevice(t, c).CanApprove {
		t.Fatal("CanApprove must be true after SAS confirmed")
	}

	// What holds up a device already let in carries its own retry, unless only removing the unfinished pairing helps.
	sc.ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_DELIVERING
	for _, tc := range []struct {
		meta security.WorkflowMeta
		want corev1.SecurityBannerAction
	}{
		{security.WorkflowMeta{ErrRaw: "relay down"}, corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY},
		{security.WorkflowMeta{ErrReason: security.WorkflowReasonPairingDeliveryExpiredRemoveCandidate}, corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_NONE},
	} {
		c.OnSecurityPollUpdate(security.PollUpdate{Kind: security.PollInitiatorDelivery, PairingID: "pair-1", Err: errors.New("held up"), Meta: tc.meta})
		if b := mustViewAddDevice(t, c).GetBanner(); !b.GetVisible() || b.GetAction() != tc.want {
			t.Fatalf("banner after %+v = %+v, want action %v", tc.meta, b, tc.want)
		}
	}
	// With that pairing removed, the page starts over instead of repeating what went wrong.
	for _, ev := range []*corev1.SecurityEvent{
		{Event: &corev1.SecurityEvent_AddDeviceClose{AddDeviceClose: &corev1.AddDeviceCloseAction{}}},
		{Event: &corev1.SecurityEvent_AddDeviceOpen{AddDeviceOpen: &corev1.AddDeviceOpenAction{}}},
	} {
		c.Dispatch(&corev1.Event{NowMs: 5350, Domain: &corev1.Event_Security{Security: ev}})
	}
	if vm := mustViewAddDevice(t, c); vm.Step != corev1.AddDeviceStep_ADD_DEVICE_STEP_IDLE || vm.GetBanner().GetVisible() {
		t.Fatalf("reopened after the unfinished pairing was removed: %+v", vm)
	}

	// Non-manager AddDevice shows NOT_MANAGER with hint.
	sc.ui.Status.IsAuthority = false
	nonMgrAdd := mustViewAddDevice(t, c)
	if nonMgrAdd.Step != corev1.AddDeviceStep_ADD_DEVICE_STEP_NOT_MANAGER || nonMgrAdd.NonManagerHint == nil {
		t.Fatalf("non-manager AddDeviceVM = %+v", nonMgrAdd)
	}

	// BuildJoinBannerState unit coverage (no string matching).
	bClock := screens.BuildJoinBannerState(nil, corev1.SecurityErrorCode_SECURITY_ERROR_CODE_CLOCK_SKEWED, 0, true, false, "retry")
	if bClock.Action != corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY || bClock.Tone != corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN {
		t.Fatalf("clock banner = %+v", bClock)
	}
	bCap := screens.BuildJoinBannerState(nil, corev1.SecurityErrorCode_SECURITY_ERROR_CODE_CAPACITY, 0, false, false, "")
	if bCap.Action != corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_NONE {
		t.Fatalf("capacity banner = %+v", bCap)
	}
}

func TestExitInvalidatesRelayPipeAuthAndDropsLateLogin(t *testing.T) {
	t.Run("SharedCanceledAndNonSharedBlockedByAccountGen", func(t *testing.T) {
		c := New()
		recBytes, devEdPub, devXPub, _, _ := bootstrapCoreToReady(t, c, "https://acct-pipe.example.com", "en", 50_000)
		randBytes := make([]byte, 256)
		_, _ = rand.Read(randBytes)
		c.Dispatch(&corev1.Event{
			NowMs: 50_050,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{
				RandomIds: []string{"id-1", "id-2"}, UnitFloats: []float64{0.5}, RandomBytes: randBytes,
			}}}},
		})

		// 1. Start sync so P2-5 shared login (EnsureAuthTokenTag) reaches in-flight LOGIN.
		startBatch := c.Dispatch(&corev1.Event{
			NowMs:  50_100,
			MonoMs: 50_100,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		var sharedChalOpID uint64
		if warmBoot := findStorageEffect(startBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP); warmBoot != nil {
			b2 := c.Dispatch(&corev1.Event{
				NowMs: 50_110,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
					OpId: warmBoot.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
					Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
				}}}},
			})
			for _, eff := range b2.Effects {
				if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
					sharedChalOpID = rpc.OpId
				}
			}
		} else {
			for _, eff := range startBatch.Effects {
				if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
					sharedChalOpID = rpc.OpId
				}
			}
		}
		if sharedChalOpID == 0 {
			t.Fatal("expected GET_CHALLENGE RelayRpcEffect from P2-5 EnsureAuthTokenTag")
		}
		chalBytes, _ := proto.Marshal(&v1.GetChallengeResponse{Challenge: []byte("pipe-challenge-1234567890")})
		signBatch := c.Dispatch(&corev1.Event{
			NowMs: 50_120,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: sharedChalOpID, ResponseBytes: chalBytes,
			}}}},
		})
		var sharedSignOpID uint64
		for _, eff := range signBatch.Effects {
			if sig := eff.GetSecurity().GetSecurityKeySign(); sig != nil {
				sharedSignOpID = sig.OpId
			}
		}
		if sharedSignOpID == 0 {
			t.Fatal("expected SecurityKeySignEffect for P2-5 shared login challenge")
		}
		loginBatch := c.Dispatch(&corev1.Event{
			NowMs: 50_130,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
				OpId: sharedSignOpID, Signature: make([]byte, ed25519.SignatureSize),
			}}}},
		})
		var sharedLoginOpID uint64
		for _, eff := range loginBatch.Effects {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN {
				sharedLoginOpID = rpc.OpId
			}
		}
		if sharedLoginOpID == 0 {
			t.Fatal("expected in-flight shared LOGIN RelayRpcEffect")
		}

		// 2. Also start a foreground HandoffAuthority action: first let its syncStates complete with a temporary token,
		// clear the token right before GET_SECURITY_STATES returns, so handoffList calls callAuthedProtoRPC(..., fgGen)
		// which invokes forceLoginToken(..., fgCheck=true, cacheResult=true) -> a NON-SHARED loginTokenTask on the P2-5 pipe.
		// Because it is non-shared, InvalidateAccountAuth() does NOT cancel/unregister its op from e.tasks:
		// when the late LOGIN response arrives, loginTokenTask.step() executes and ONLY accountGen stops it.
		// Bump fgGen > 0 so callAuthedProtoRPC(..., t.fgGen, ...) sets fgCheck=true and takes forceLoginToken (non-shared).
		c.Dispatch(&corev1.Event{
			NowMs:  50_132,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityForeground{SecurityForeground: &corev1.SecurityForegroundEvent{Foreground: false}}}},
		})
		c.Dispatch(&corev1.Event{
			NowMs:  50_133,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityForeground{SecurityForeground: &corev1.SecurityForegroundEvent{Foreground: true}}}},
		})
		c.m.sync.SecurityEngine().SetAuthToken("tmp-sync-tok", 999_999_999)
		c.m.ensureSec().ui.HandoffConfirmTargetID = "target-dev"
		fgBatch := c.Dispatch(&corev1.Event{
			NowMs: 50_135,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_HandoffAction{HandoffAction: &corev1.HandoffAction{
				Kind: corev1.HandoffActionKind_HANDOFF_ACTION_KIND_CONFIRM_TRANSFER,
			}}}},
		})
		var syncStatesOpID uint64
		for _, eff := range fgBatch.Effects {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
				syncStatesOpID = rpc.OpId
			}
		}
		if syncStatesOpID == 0 {
			t.Fatalf("expected GET_SECURITY_STATES from HandoffAuthority, got %+v", fgBatch.Effects)
		}
		// Clear cached token before GET_SECURITY_STATES finishes so handoffList takes the non-shared forceLoginToken path.
		c.m.sync.SecurityEngine().SetAuthToken("", 0)
		statesBytes, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: 1})
		nsChalBatch := c.Dispatch(&corev1.Event{
			NowMs: 50_145,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          syncStatesOpID,
				ResponseBytes: statesBytes,
			}}}},
		})
		var nsChalOpID uint64
		for _, eff := range nsChalBatch.Effects {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
				nsChalOpID = rpc.OpId
			}
		}
		if nsChalOpID == 0 {
			t.Logf("syncStatesOpID=%d", syncStatesOpID)
			for _, eff := range nsChalBatch.Effects {
				t.Logf("nsChalBatch eff: %T %+v", eff.Domain, eff.Domain)
			}
			t.Fatal("expected GET_CHALLENGE RelayRpcEffect for non-shared foreground loginTokenTask")
		}
		nsChalBytes, _ := proto.Marshal(&v1.GetChallengeResponse{Challenge: []byte("nonshared-chal-1234567890")})
		nsSignBatch := c.Dispatch(&corev1.Event{
			NowMs: 50_150,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: nsChalOpID, ResponseBytes: nsChalBytes,
			}}}},
		})
		var nsSignOpID uint64
		for _, eff := range nsSignBatch.Effects {
			if sig := eff.GetSecurity().GetSecurityKeySign(); sig != nil {
				nsSignOpID = sig.OpId
			}
		}
		if nsSignOpID == 0 {
			t.Fatal("expected SecurityKeySignEffect for non-shared foreground loginTokenTask")
		}
		nsLoginBatch := c.Dispatch(&corev1.Event{
			NowMs: 50_155,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
				OpId: nsSignOpID, Signature: make([]byte, ed25519.SignatureSize),
			}}}},
		})
		var nsLoginOpID uint64
		for _, eff := range nsLoginBatch.Effects {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN {
				nsLoginOpID = rpc.OpId
			}
		}
		if nsLoginOpID == 0 || nsLoginOpID == sharedLoginOpID {
			t.Fatalf("expected distinct in-flight non-shared LOGIN RelayRpcEffect, got %d (shared=%d)", nsLoginOpID, sharedLoginOpID)
		}

		// 3. Begin exit while both LOGIN RPCs are in flight -> 3s timeout fires -> proceedExitClearSecurity invalidates auth.
		reqBatch := c.Dispatch(&corev1.Event{
			NowMs:  50_200,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{ExitRequest: &corev1.ExitRequestAction{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT}}}},
		})
		adv1 := findStorageEffect(reqBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		c.Dispatch(&corev1.Event{
			NowMs: 50_210,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId: adv1.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
				Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
			}}}},
		})
		confBatch := c.Dispatch(&corev1.Event{
			NowMs:  50_220,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: true}}}},
		})
		adv2 := findStorageEffect(confBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		execBatch := c.Dispatch(&corev1.Event{
			NowMs: 50_230,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId: adv2.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
				Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
			}}}},
		})
		var timerID uint64
		for _, eff := range execBatch.Effects {
			if te := eff.GetLifecycle().GetScheduleTimer(); te != nil && te.Key == exitPushUnregisterTimerKey {
				timerID = te.TimerId
			}
		}
		if timerID == 0 {
			t.Fatal("expected 3s exit push-unregister timer")
		}
		timeoutBatch := c.Dispatch(&corev1.Event{
			NowMs:  53_300,
			MonoMs: 53_300,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{
				Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: exitPushUnregisterTimerKey, TimerId: timerID,
			}}}},
		})
		canceledShared := false
		canceledNonShared := false
		for _, eff := range timeoutBatch.Effects {
			if cxl := eff.GetTransport().GetRelayRpcCancel(); cxl != nil {
				if cxl.OpId == sharedLoginOpID {
					canceledShared = true
				}
				if cxl.OpId == nsLoginOpID {
					canceledNonShared = true
				}
			}
		}
		if !canceledShared {
			t.Fatalf("expected RelayRpcCancelEffect for in-flight shared LOGIN op %d on exit", sharedLoginOpID)
		}
		if canceledNonShared {
			t.Fatalf("non-shared LOGIN op %d should remain registered so accountGen guard is exercised", nsLoginOpID)
		}

		// 4. Late LOGIN response arrives for the still-registered NON-SHARED op: ONLY accountGen in loginTokenTask.step()
		// can block it from caching the token, emitting SecurityTokenUpdatedEffect, and starting CREATE_PAIRING.
		loginRespBytes, _ := proto.Marshal(&v1.LoginResponse{Token: "stale-nonshared-token-must-be-dropped", ExpiresMs: 999_999_999})
		lateBatch := c.Dispatch(&corev1.Event{
			NowMs: 53_350,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: nsLoginOpID, ResponseBytes: loginRespBytes,
			}}}},
		})
		for _, eff := range lateBatch.Effects {
			if eff.GetSecurity().GetSecurityTokenUpdated() != nil {
				t.Fatalf("late non-shared P2-5 login after exit must NOT emit SecurityTokenUpdatedEffect: %+v", eff.GetSecurity().GetSecurityTokenUpdated())
			}
			if eff.GetSecurity().GetSecurityStorage() != nil {
				t.Fatalf("late non-shared P2-5 login after exit must NOT write storage: %+v", eff.GetSecurity().GetSecurityStorage())
			}
			if eff.GetTransport().GetRelayRpc() != nil {
				t.Fatalf("late non-shared P2-5 login after exit must NOT start new RelayRpcEffect: %+v", eff.GetTransport().GetRelayRpc())
			}
		}
		if tok := c.m.sync.SecurityEngine().CachedAuthToken(); tok != "" {
			t.Fatalf("expected empty cached auth token after late non-shared P2-5 login, got %q", tok)
		}
	})

	t.Run("WarmTokenBlockedByAccountGen", func(t *testing.T) {
		c := New()
		recBytes, devEdPub, devXPub, _, _ := bootstrapCoreToReady(t, c, "https://acct-warm.example.com", "en", 55_000)

		// Start sync -> EnsureAuthTokenTag issues READ_BOOTSTRAP via warmTokenTask (remains registered in e.tasks).
		startBatch := c.Dispatch(&corev1.Event{
			NowMs:  55_100,
			MonoMs: 55_100,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		warmBoot := findStorageEffect(startBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		if warmBoot == nil {
			t.Fatal("expected READ_BOOTSTRAP from warmTokenTask on P2-5 sync start")
		}

		// Begin exit -> 3s timeout -> proceedExitClearSecurity -> InvalidateAccountAuth bumps accountGen.
		reqBatch := c.Dispatch(&corev1.Event{
			NowMs:  55_200,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{ExitRequest: &corev1.ExitRequestAction{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT}}}},
		})
		adv1 := findStorageEffect(reqBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		c.Dispatch(&corev1.Event{
			NowMs: 55_210,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId: adv1.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
				Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
			}}}},
		})
		confBatch := c.Dispatch(&corev1.Event{
			NowMs:  55_220,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: true}}}},
		})
		adv2 := findStorageEffect(confBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		execBatch := c.Dispatch(&corev1.Event{
			NowMs: 55_230,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId: adv2.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
				Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
			}}}},
		})
		var timerID uint64
		for _, eff := range execBatch.Effects {
			if te := eff.GetLifecycle().GetScheduleTimer(); te != nil && te.Key == exitPushUnregisterTimerKey {
				timerID = te.TimerId
			}
		}
		if timerID == 0 {
			t.Fatal("expected 3s exit push-unregister timer")
		}
		c.Dispatch(&corev1.Event{
			NowMs:  58_300,
			MonoMs: 58_300,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{
				Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: exitPushUnregisterTimerKey, TimerId: timerID,
			}}}},
		})

		// Deliver late READ_BOOTSTRAP with a fresh persisted LoginToken: ONLY warmTokenTask.step accountGen check blocks it.
		lateWarm := c.Dispatch(&corev1.Event{
			NowMs: 58_350,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:                warmBoot.OpId,
				LoginToken:          "stale-warm-token-must-be-dropped",
				LoginTokenExpiresMs: 999_999_999,
			}}}},
		})
		for _, eff := range lateWarm.Effects {
			if eff.GetSecurity().GetSecurityTokenUpdated() != nil || eff.GetTransport().GetRelayRpc() != nil || eff.GetTransport().GetOpenStream() != nil {
				t.Fatalf("late warmTokenTask result after exit must be discarded, got %+v", eff)
			}
		}
		if tok := c.m.sync.SecurityEngine().CachedAuthToken(); tok != "" {
			t.Fatalf("expected empty cached auth token after late warmTokenTask, got %q", tok)
		}
	})
}

func TestExitClearSecurityFailureResumesAccountAuth(t *testing.T) {
	c := New()
	recBytes, devEdPub, devXPub, devXPriv, _, machineID := bootstrapCoreToReadyWithMachine(t, c, "https://acct-resume.example.com", "en", 59_000)
	randBytes := make([]byte, 512)
	_, _ = rand.Read(randBytes)
	c.Dispatch(&corev1.Event{
		NowMs: 59_020,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{
			RandomIds: []string{"req-resume-1", "att-resume-1", "req-resume-2", "att-resume-2"}, UnitFloats: []float64{0.3, 0.7}, RandomBytes: randBytes,
		}}}},
	})
	c.m.sync.SecurityEngine().SetAuthToken("initial-tok", 999_999_999)
	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  59_050,
		MonoMs: 59_050,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	// Finish beginConnect's background requestSyncSecurity (READ -> WRITE_CAS -> KeyAgree -> GET_SECURITY_STATES) so syncInFlight is idle.
	for q := append([]*corev1.Effect(nil), startBatch.Effects...); len(q) > 0; {
		eff := q[0]
		q = q[1:]
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil {
			switch st.Op {
			case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ:
				b := c.Dispatch(&corev1.Event{
					NowMs: 59_052,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
						OpId: st.OpId, Found: true, Revision: "1", Data: recBytes,
					}}}},
				})
				q = append(q, b.Effects...)
			case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS,
				corev1.SecurityStorageOp_SECURITY_STORAGE_OP_BATCH_COMMIT:
				b := c.Dispatch(&corev1.Event{
					NowMs:  59_055,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: st.OpId}}}},
				})
				q = append(q, b.Effects...)
			}
		} else if ka := eff.GetSecurity().GetSecurityKeyAgree(); ka != nil {
			peerPub, _ := ecdh.X25519().NewPublicKey(ka.PeerPublic)
			shared, _ := devXPriv.ECDH(peerPub)
			b := c.Dispatch(&corev1.Event{
				NowMs:  59_057,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: ka.OpId, Shared: shared}}}},
			})
			q = append(q, b.Effects...)
		} else if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			stBytes, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: 2})
			b := c.Dispatch(&corev1.Event{
				NowMs:  59_060,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: rpc.OpId, ResponseBytes: stBytes}}}},
			})
			q = append(q, b.Effects...)
		}
	}

	// Request exit -> Confirm -> PushUnregistered -> proceedExitClearSecurity (sets exitingAccount=true).
	reqBatch := c.Dispatch(&corev1.Event{
		NowMs:  59_100,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{ExitRequest: &corev1.ExitRequestAction{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT}}}},
	})
	adv1 := findStorageEffect(reqBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	c.Dispatch(&corev1.Event{
		NowMs: 59_110,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId: adv1.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
			Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
		}}}},
	})
	confBatch := c.Dispatch(&corev1.Event{
		NowMs:  59_120,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: true}}}},
	})
	adv2 := findStorageEffect(confBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	execBatch := c.Dispatch(&corev1.Event{
		NowMs: 59_130,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId: adv2.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
			Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
		}}}},
	})
	unreg := findUnregisterPushEffect(execBatch)
	if unreg == nil {
		t.Fatal("expected UnregisterPushOnExitEffect")
	}
	clearBatch := c.Dispatch(&corev1.Event{
		NowMs:  59_140,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{PushUnregistered: &corev1.PushUnregisteredEvent{OpId: unreg.OpId}}}},
	})
	clearEff := findStorageEffect(clearBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL)
	if clearEff == nil {
		t.Fatal("expected SECURITY_STORAGE_OP_CLEAR_ALL")
	}

	// ClearSecurity fails -> enters EXIT_CONFIRM_STEP_FAILED and must reset exitingAccount.
	c.Dispatch(&corev1.Event{
		NowMs: 59_150,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId:  clearEff.OpId,
			Error: "keystore temporarily unavailable",
		}}}},
	})
	if vm := mustViewExitConfirm(t, c); vm.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED {
		t.Fatalf("expected EXIT_CONFIRM_STEP_FAILED, got %v", vm.Step)
	}

	// User cancels exit and stays on the original account.
	c.Dispatch(&corev1.Event{
		NowMs:  59_160,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: false}}}},
	})
	if vm := mustViewExitConfirm(t, c); vm.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED {
		t.Fatalf("expected EXIT_CONFIRM_STEP_CLOSED after cancel, got %v", vm.Step)
	}

	// 1. SyncNow must be able to log in again and obtain a fresh token.
	syncBatch := c.Dispatch(&corev1.Event{
		NowMs: 59_200,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityAction{SecurityAction: &corev1.SecurityWorkflowActionEvent{
			ActionId: 77,
			Action:   &corev1.SecurityWorkflowActionEvent_SyncNow{SyncNow: &corev1.SecuritySyncNowAction{}},
		}}}},
	})
	var chalOpID uint64
	if warm := findStorageEffect(syncBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP); warm != nil {
		b2 := c.Dispatch(&corev1.Event{
			NowMs:  59_205,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: warm.OpId}}}},
		})
		for _, eff := range b2.Effects {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
				chalOpID = rpc.OpId
			}
		}
	} else {
		for _, eff := range syncBatch.Effects {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
				chalOpID = rpc.OpId
			}
		}
	}
	if chalOpID == 0 {
		for _, eff := range syncBatch.Effects {
			t.Logf("syncBatch eff: %T %+v", eff.Domain, eff.Domain)
		}
		t.Fatal("expected GET_CHALLENGE from SyncNow after failed exit")
	}
	chalBytes, _ := proto.Marshal(&v1.GetChallengeResponse{Challenge: []byte("resume-challenge-12345678")})
	signBatch := c.Dispatch(&corev1.Event{
		NowMs: 59_210,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: chalOpID, ResponseBytes: chalBytes,
		}}}},
	})
	var signOpID uint64
	for _, eff := range signBatch.Effects {
		if sig := eff.GetSecurity().GetSecurityKeySign(); sig != nil {
			signOpID = sig.OpId
		}
	}
	if signOpID == 0 {
		t.Fatal("expected SecurityKeySignEffect for SyncNow login")
	}
	loginReqBatch := c.Dispatch(&corev1.Event{
		NowMs: 59_215,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
			OpId: signOpID, Signature: make([]byte, ed25519.SignatureSize),
		}}}},
	})
	var loginOpID uint64
	for _, eff := range loginReqBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN {
			loginOpID = rpc.OpId
		}
	}
	if loginOpID == 0 {
		t.Fatal("expected LOGIN RelayRpcEffect from SyncNow")
	}
	loginRespBytes, _ := proto.Marshal(&v1.LoginResponse{Token: "resumed-tok-1", ExpiresMs: 999_999_999})
	c.Dispatch(&corev1.Event{
		NowMs: 59_220,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: loginOpID, ResponseBytes: loginRespBytes,
		}}}},
	})
	if tok := c.m.sync.SecurityEngine().CachedAuthToken(); tok != "resumed-tok-1" {
		t.Fatalf("expected SyncNow to populate fresh token, got %q", tok)
	}

	// 2. Forward command (OpenTerminal) while sync.cachedToken is still empty (cleared by InvalidateAccountAuthForExit)
	// must pass finishForwardAuth (exitingAccount must be false) and emit HEALTHZ -> FORWARD.
	c.m.sync.SecurityEngine().SeedSessionKey("sess-exit-fwd", make([]byte, 32))
	termOpenBatch := c.Dispatch(&corev1.Event{
		NowMs:      59_228,
		MonoMs:     59_228,
		RandomIds:  []string{"stream-exit-fwd-1", "req-exit-fwd-1", "att-exit-fwd-1"},
		UnitFloats: []float64{0.5},
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{TerminalOpen: &corev1.TerminalOpenAction{
			OpId:      701,
			SessionId: "sess-exit-fwd",
			MachineId: machineID,
		}}}},
	})
	var exitTermStreamID string
	var exitTermLegID []byte
	for _, eff := range termOpenBatch.Effects {
		if open := eff.GetTransport().GetTerminalOpenSocket(); open != nil {
			exitTermStreamID = open.StreamId
			exitTermLegID = open.LegId
		}
	}
	if exitTermStreamID == "" {
		t.Fatal("expected TerminalOpenSocketEffect after failed exit")
	}
	cmdBatch := c.Dispatch(&corev1.Event{
		NowMs:  59_230,
		MonoMs: 59_230,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{TerminalSocket: &corev1.TerminalSocketEvent{
			StreamId: exitTermStreamID,
			LegId:    exitTermLegID,
			Opened:   true,
		}}}},
	})
	var sealSignOpID uint64
	for _, eff := range cmdBatch.Effects {
		if sig := eff.GetSecurity().GetSecurityKeySign(); sig != nil {
			sealSignOpID = sig.OpId
		}
	}
	if sealSignOpID == 0 {
		t.Fatal("expected SecurityKeySignEffect to seal Forward command")
	}
	hzBatch := c.Dispatch(&corev1.Event{
		NowMs:  59_235,
		MonoMs: 59_235,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
			OpId: sealSignOpID, Signature: make([]byte, ed25519.SignatureSize),
		}}}},
	})
	var hzOpID uint64
	for _, eff := range hzBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ {
			hzOpID = rpc.OpId
		}
		if ts := eff.GetTransport().GetTerminalStateChanged(); ts != nil && ts.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
			t.Fatalf("Forward command must NOT fail with auth error after failed exit, got %+v", ts)
		}
	}
	if hzOpID == 0 {
		t.Fatal("expected HEALTHZ RelayRpcEffect for Forward command after failed exit")
	}
	fwdBatch := c.Dispatch(&corev1.Event{
		NowMs:  59_240,
		MonoMs: 59_240,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:       hzOpID,
			RelayEpoch: "ep-resumed",
		}}}},
	})
	var fwdOpID uint64
	for _, eff := range fwdBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			fwdOpID = rpc.OpId
		}
	}
	if fwdOpID == 0 {
		t.Fatal("expected FORWARD RelayRpcEffect after HEALTHZ epoch")
	}

	// 3. Sync reconnect must also accept the fresh token in handleTokenResult (exitingAccount must be false) and emit OpenStream.
	reconnBatch := c.Dispatch(&corev1.Event{
		NowMs:  59_250,
		MonoMs: 59_250,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW},
		}}},
	})
	var openedStream *corev1.OpenStreamEffect
	for _, eff := range reconnBatch.Effects {
		if os := eff.GetTransport().GetOpenStream(); os != nil {
			openedStream = os
		}
	}
	if openedStream == nil || openedStream.Token != "resumed-tok-1" {
		t.Fatalf("expected OpenStreamEffect with resumed-tok-1 after failed exit, got %+v", openedStream)
	}
}

func TestExitInPlaceResetClearsRelayPipeStateAndPreservesCounters(t *testing.T) {
	c := New()
	_, _, _, _, _, machineID := bootstrapCoreToReadyWithMachine(t, c, "https://acct-reset.example.com", "en", 60_000)
	randBytes := make([]byte, 512)
	_, _ = rand.Read(randBytes)
	c.Dispatch(&corev1.Event{
		NowMs: 60_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{
			RandomIds:   []string{"stream-reset-1", "req-fwd-1", "att-fwd-1", "req-hz-1", "att-hz-1"},
			UnitFloats:  []float64{0.2, 0.5, 0.8},
			RandomBytes: randBytes,
		}}}},
	})

	// Install a cached token + session seed so GetImage, PushRpc, TerminalOpen, Forward, and PrefsPut all go in-flight on the P2-5 pipe.
	c.m.sync.SecurityEngine().SetAuthToken("active-pipe-token", 999_999_999)
	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  60_050,
		MonoMs: 60_050,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var legID uint64
	for _, eff := range startBatch.Effects {
		if os := eff.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	if legID != 0 {
		c.Dispatch(&corev1.Event{
			NowMs:  60_055,
			MonoMs: 60_055,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{
				LegId:        legID,
				ServerTimeMs: 60_055,
			}}}},
		})
	}
	c.m.sync.SecurityEngine().SeedSessionKey("sess-pipe-1", make([]byte, 32))

	imgBatch := c.Dispatch(&corev1.Event{
		NowMs: 60_100,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SessionFetchImage{SessionFetchImage: &corev1.SessionFetchImageAction{
			OpId: 901, SessionId: "sess-pipe-1", ImageId: "img-1", MachineId: "m-1",
		}}}},
	})
	var imgRpcOpID uint64
	for _, eff := range imgBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_IMAGE {
			imgRpcOpID = rpc.OpId
		}
	}
	if imgRpcOpID == 0 {
		t.Fatal("expected GET_IMAGE RelayRpcEffect")
	}

	pushBatch := c.Dispatch(&corev1.Event{
		NowMs: 60_102,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_PushRpc{PushRpc: &corev1.PushRpcAction{
			OpId:   902,
			GetKey: true,
		}}}},
	})
	var pushRpcOpID uint64
	for _, eff := range pushBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PUSH_KEY {
			pushRpcOpID = rpc.OpId
		}
	}
	if pushRpcOpID == 0 {
		t.Fatal("expected GET_PUSH_KEY RelayRpcEffect")
	}

	termBatch := c.Dispatch(&corev1.Event{
		NowMs: 60_104,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{TerminalOpen: &corev1.TerminalOpenAction{
			OpId: 903, SessionId: "sess-pipe-1", MachineId: machineID,
		}}}},
	})
	var streamID string
	var termLegID []byte
	for _, eff := range termBatch.Effects {
		if open := eff.GetTransport().GetTerminalOpenSocket(); open != nil {
			streamID = open.StreamId
			termLegID = open.LegId
		}
	}
	if streamID == "" {
		t.Fatal("expected TerminalOpenSocketEffect")
	}

	// Put a Forward command in flight: TerminalSocket(Opened) -> OpenTerminal -> KeySign -> HEALTHZ -> epoch -> FORWARD.
	fwdStartBatch := c.Dispatch(&corev1.Event{
		NowMs:  60_104,
		MonoMs: 60_104,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{TerminalSocket: &corev1.TerminalSocketEvent{
			StreamId: streamID,
			LegId:    termLegID,
			Opened:   true,
		}}}},
	})
	var fwdSignOpID uint64
	for _, eff := range fwdStartBatch.Effects {
		if sig := eff.GetSecurity().GetSecurityKeySign(); sig != nil {
			fwdSignOpID = sig.OpId
		}
	}
	if fwdSignOpID == 0 {
		t.Fatal("expected SecurityKeySignEffect for Forward OpenTerminal command")
	}
	fwdHzBatch := c.Dispatch(&corev1.Event{
		NowMs:  60_104,
		MonoMs: 60_104,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
			OpId: fwdSignOpID, Signature: make([]byte, ed25519.SignatureSize),
		}}}},
	})
	var fwdHzOpID uint64
	for _, eff := range fwdHzBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ {
			fwdHzOpID = rpc.OpId
		}
	}
	if fwdHzOpID == 0 {
		t.Fatal("expected initial HEALTHZ RelayRpcEffect before Forward")
	}
	fwdEmitBatch := c.Dispatch(&corev1.Event{
		NowMs:  60_104,
		MonoMs: 60_104,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:       fwdHzOpID,
			RelayEpoch: "ep-reset-1",
		}}}},
	})
	var fwdRpcOpID uint64
	for _, eff := range fwdEmitBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			fwdRpcOpID = rpc.OpId
		}
	}
	if fwdRpcOpID == 0 {
		t.Fatal("expected in-flight FORWARD RelayRpcEffect")
	}

	// Put a PUT_ACCOUNT_PREFS RPC in flight: ProjectTogglePin -> GET_ACCOUNT_PREFS -> KeySign -> PUT_ACCOUNT_PREFS.
	prefsGetBatch := c.Dispatch(&corev1.Event{
		NowMs:  60_104,
		MonoMs: 60_104,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectTogglePin{ProjectTogglePin: &corev1.ProjectKeyAction{
			ProjectKey: "/work/pin-me",
		}}}},
	})
	var prefsGetOpID uint64
	for _, eff := range prefsGetBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
			prefsGetOpID = rpc.OpId
		}
	}
	if prefsGetOpID == 0 {
		t.Fatal("expected GET_ACCOUNT_PREFS RelayRpcEffect from ProjectTogglePin")
	}
	emptyPrefsResp, _ := proto.Marshal(&v1.GetAccountPrefsResponse{
		Object: &v1.AccountPrefsObject{ObjectId: "project-prefs", Revision: 0},
	})
	prefsSignBatch := c.Dispatch(&corev1.Event{
		NowMs:  60_104,
		MonoMs: 60_104,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          prefsGetOpID,
			ResponseBytes: emptyPrefsResp,
		}}}},
	})
	var prefsSignOpID uint64
	for _, eff := range prefsSignBatch.Effects {
		if sig := eff.GetSecurity().GetSecurityKeySign(); sig != nil {
			prefsSignOpID = sig.OpId
		}
	}
	if prefsSignOpID == 0 {
		t.Fatal("expected SecurityKeySignEffect to seal PUT_ACCOUNT_PREFS")
	}
	prefsPutBatch := c.Dispatch(&corev1.Event{
		NowMs:  60_104,
		MonoMs: 60_104,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
			OpId: prefsSignOpID, Signature: make([]byte, ed25519.SignatureSize),
		}}}},
	})
	var prefsPutRpcOpID uint64
	for _, eff := range prefsPutBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS {
			prefsPutRpcOpID = rpc.OpId
		}
	}
	if prefsPutRpcOpID == 0 {
		t.Fatal("expected in-flight PUT_ACCOUNT_PREFS RelayRpcEffect")
	}

	imgRetryBatch := c.Dispatch(&corev1.Event{
		NowMs: 60_105,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SessionFetchImage{SessionFetchImage: &corev1.SessionFetchImageAction{
			OpId: 904, SessionId: "sess-pipe-1", ImageId: "img-401", MachineId: "m-1",
		}}}},
	})
	var img401RpcOpID uint64
	for _, eff := range imgRetryBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_IMAGE {
			img401RpcOpID = rpc.OpId
		}
	}
	if img401RpcOpID == 0 {
		t.Fatal("expected second GET_IMAGE RelayRpcEffect")
	}
	// Return 401 UNAUTHENTICATED for img-401 so it queues in authRetryQueue waiting on EnsureAuthTokenTag,
	// and issue a second PushRpcAction (905) while token refresh is in flight so it waits in secOpPushAuth.
	c.Dispatch(&corev1.Event{
		NowMs: 60_108,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: testrelay.ConnectErrorResult(img401RpcOpID, security.ConnectCodeUnauthenticated, "expired"),
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 60_112,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_PushRpc{PushRpc: &corev1.PushRpcAction{
			OpId:   905,
			GetKey: true,
		}}}},
	})

	preOpSeq := c.m.sync.NextOpSeq()
	preRelayOpSeq := c.m.sync.NextRelayOpSeq()
	preLegSeq := c.m.sync.NextLegSeq()
	preSecOpID := c.m.sync.SecurityEngine().NextOpID()
	if preRelayOpSeq == 0 {
		t.Fatal("expected non-zero NextRelayOpSeq before reset")
	}

	// Execute in-place exit reset via ExternalLogoutEvent.
	resetBatch := c.Dispatch(&corev1.Event{
		NowMs:  60_200,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{ExternalLogout: &corev1.ExternalLogoutEvent{}}}},
	})

	var sawImgCancel, sawPushCancel, sawFwdCancel, sawPrefsPutCancel, sawImgSettled, sawImg401Settled, sawPushSettled, sawPushAuthSettled, sawTermClose, sawTermClosed, sawRuntimeInactive bool
	for _, eff := range resetBatch.Effects {
		if cxl := eff.GetTransport().GetRelayRpcCancel(); cxl != nil {
			if cxl.OpId == imgRpcOpID {
				sawImgCancel = true
			}
			if cxl.OpId == pushRpcOpID {
				sawPushCancel = true
			}
			if cxl.OpId == fwdRpcOpID {
				sawFwdCancel = true
			}
			if cxl.OpId == prefsPutRpcOpID {
				sawPrefsPutCancel = true
			}
		}
		if img := eff.GetMedia().GetSessionImageLoaded(); img != nil && img.Status == corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_ERROR {
			if img.OpId == 901 && img.ErrorCode == "canceled" {
				sawImgSettled = true
			}
			if img.OpId == 904 {
				sawImg401Settled = true
			}
		}
		if pr := eff.GetTransport().GetPushRpcResult(); pr != nil && !pr.Ok {
			if pr.OpId == 902 && pr.Error == "canceled" {
				sawPushSettled = true
			}
			if pr.OpId == 905 {
				sawPushAuthSettled = true
			}
		}
		if tc := eff.GetTransport().GetTerminalCloseSocket(); tc != nil && tc.StreamId == streamID {
			sawTermClose = true
		}
		if ts := eff.GetTransport().GetTerminalStateChanged(); ts != nil && ts.OpId == 903 &&
			ts.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
			sawTermClosed = true
		}
		if rt := eff.GetSecurity().GetAccountRuntimeChanged(); rt != nil && !rt.Active && !rt.Removed {
			sawRuntimeInactive = true
		}
	}
	if !sawImgCancel || !sawPushCancel || !sawFwdCancel || !sawPrefsPutCancel || !sawImgSettled || !sawImg401Settled || !sawPushSettled || !sawPushAuthSettled || !sawTermClose || !sawTermClosed || !sawRuntimeInactive {
		t.Fatalf("incomplete exit cleanup: imgCancel=%v pushCancel=%v fwdCancel=%v prefsPutCancel=%v imgSettled=%v img401Settled=%v pushSettled=%v pushAuthSettled=%v termClose=%v termClosed=%v runtimeInactive=%v",
			sawImgCancel, sawPushCancel, sawFwdCancel, sawPrefsPutCancel, sawImgSettled, sawImg401Settled, sawPushSettled, sawPushAuthSettled, sawTermClose, sawTermClosed, sawRuntimeInactive)
	}

	// Post-reset invariants: token cache cleared, all op_id counters monotonic.
	if tok := c.m.sync.SecurityEngine().CachedAuthToken(); tok != "" {
		t.Fatalf("cached auth token must be empty after reset, got %q", tok)
	}
	if c.m.sync.NextOpSeq() < preOpSeq || c.m.sync.NextRelayOpSeq() < preRelayOpSeq ||
		c.m.sync.NextLegSeq() < preLegSeq || c.m.sync.SecurityEngine().NextOpID() < preSecOpID {
		t.Fatalf("monotonic counters regressed across reset: opSeq %d<%d relaySeq %d<%d legSeq %d<%d secOpID %d<%d",
			c.m.sync.NextOpSeq(), preOpSeq, c.m.sync.NextRelayOpSeq(), preRelayOpSeq,
			c.m.sync.NextLegSeq(), preLegSeq, c.m.sync.SecurityEngine().NextOpID(), preSecOpID)
	}
	if vm := mustViewAppRoot(t, c); vm.Stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING {
		t.Fatalf("expected ONBOARDING after reset, got %v", vm.Stage)
	}

	// Also cover the forLogout branch for in-flight HEALTHZ with a waiting Forward command (when relayEpoch is not yet populated).
	cHz := New()
	_, _, _, _, _, hzMachineID := bootstrapCoreToReadyWithMachine(t, cHz, "https://acct-hz.example.com", "en", 70_000)
	cHz.Dispatch(&corev1.Event{
		NowMs: 70_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{
			RandomIds:   []string{"stream-hz-only-1", "req-hz-only-1", "att-hz-only-1"},
			UnitFloats:  []float64{0.4},
			RandomBytes: randBytes,
		}}}},
	})
	cHz.m.sync.SecurityEngine().SetAuthToken("active-hz-token", 999_999_999)
	cHz.m.sync.SecurityEngine().SeedSessionKey("sess-hz-only-1", make([]byte, 32))
	cHz.Dispatch(&corev1.Event{
		NowMs:  70_020,
		MonoMs: 70_020,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	hzTermOpenBatch := cHz.Dispatch(&corev1.Event{
		NowMs:  70_025,
		MonoMs: 70_025,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{TerminalOpen: &corev1.TerminalOpenAction{
			OpId:      907,
			SessionId: "sess-hz-only-1",
			MachineId: hzMachineID,
		}}}},
	})
	var hzTermStreamID string
	var hzTermLegID []byte
	for _, eff := range hzTermOpenBatch.Effects {
		if open := eff.GetTransport().GetTerminalOpenSocket(); open != nil {
			hzTermStreamID = open.StreamId
			hzTermLegID = open.LegId
		}
	}
	if hzTermStreamID == "" {
		t.Fatal("expected TerminalOpenSocketEffect for Healthz-waiting command 907")
	}
	hzCmdBatch := cHz.Dispatch(&corev1.Event{
		NowMs:  70_030,
		MonoMs: 70_030,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{TerminalSocket: &corev1.TerminalSocketEvent{
			StreamId: hzTermStreamID,
			LegId:    hzTermLegID,
			Opened:   true,
		}}}},
	})
	var hzSignOpID uint64
	for _, eff := range hzCmdBatch.Effects {
		if sig := eff.GetSecurity().GetSecurityKeySign(); sig != nil {
			hzSignOpID = sig.OpId
		}
	}
	if hzSignOpID == 0 {
		t.Fatal("expected SecurityKeySignEffect for Healthz-waiting command 907")
	}
	hzEmitBatch := cHz.Dispatch(&corev1.Event{
		NowMs:  70_035,
		MonoMs: 70_035,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
			OpId: hzSignOpID, Signature: make([]byte, ed25519.SignatureSize),
		}}}},
	})
	var healthzOpID uint64
	for _, eff := range hzEmitBatch.Effects {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ {
			healthzOpID = rpc.OpId
		}
	}
	if healthzOpID == 0 {
		t.Fatal("expected in-flight HEALTHZ RelayRpcEffect with waiter")
	}
	hzResetBatch := cHz.Dispatch(&corev1.Event{
		NowMs:  70_050,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{ExternalLogout: &corev1.ExternalLogoutEvent{}}}},
	})
	var sawHzCancel, sawHzWaiterSettled bool
	for _, eff := range hzResetBatch.Effects {
		if cxl := eff.GetTransport().GetRelayRpcCancel(); cxl != nil && cxl.OpId == healthzOpID {
			sawHzCancel = true
		}
		if ts := eff.GetTransport().GetTerminalStateChanged(); ts != nil && ts.OpId == 907 &&
			ts.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
			sawHzWaiterSettled = true
		}
	}
	if !sawHzCancel || !sawHzWaiterSettled {
		t.Fatalf("incomplete HEALTHZ logout cleanup: sawHzCancel=%v sawHzWaiterSettled=%v", sawHzCancel, sawHzWaiterSettled)
	}
}

func TestAppRootDismissUpgradeNoticeMarksDirty(t *testing.T) {
	c := New()
	batch := c.Dispatch(&corev1.Event{
		NowMs: 1000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
			ClientInit: &corev1.ClientInitEvent{Platform: "ios", Foreground: true, NetworkAvailable: true},
		}}},
	})
	bootEff := findStorageEffect(batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if bootEff == nil {
		t.Fatal("expected READ_BOOTSTRAP storage effect")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1050,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:          bootEff.OpId,
				LegacyCleared: true,
			},
		}}},
	})
	if !mustViewOnboarding(t, c).ShowLegacyRepairBanner {
		t.Fatal("expected ShowLegacyRepairBanner=true after LegacyCleared bootstrap")
	}

	dismissBatch := c.Dispatch(&corev1.Event{
		NowMs: 1100,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AppRootDismissUpgradeNotice{
			AppRootDismissUpgradeNotice: &corev1.AppRootDismissUpgradeNoticeAction{},
		}}},
	})
	var sawDismissEff, sawAppRootDirty, sawOnboardingDirty bool
	for _, eff := range dismissBatch.Effects {
		if eff.GetSecurity().GetDismissUpgradeNotice() != nil {
			sawDismissEff = true
		}
		if rnd := eff.GetLifecycle().GetRender(); rnd != nil {
			for _, s := range rnd.Screens {
				if s == corev1.ScreenTarget_SCREEN_TARGET_APP_ROOT {
					sawAppRootDirty = true
				}
				if s == corev1.ScreenTarget_SCREEN_TARGET_ONBOARDING {
					sawOnboardingDirty = true
				}
			}
		}
	}
	if !sawDismissEff || !sawAppRootDirty || !sawOnboardingDirty {
		t.Fatalf("dismiss batch missing effects/invalidations: dismiss=%v appRoot=%v onboarding=%v", sawDismissEff, sawAppRootDirty, sawOnboardingDirty)
	}
	if mustViewOnboarding(t, c).ShowLegacyRepairBanner {
		t.Fatal("expected ShowLegacyRepairBanner=false immediately after AppRootDismissUpgradeNotice")
	}
}

func TestAccountSecurityReturnToOverviewPreservesSuccessNotice(t *testing.T) {
	c := New()
	sc := c.m.ensureSec()
	sc.ui.SecSubpage = corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY
	sc.ui.SecSuccessNotice = text.Msg(text.KeySecurityRecoveryCodeUpdatedThePreviousCodeAndPendingRecovery)

	// Returning from ROTATE_RECOVERY to OVERVIEW keeps the just-published success notice visible.
	c.Dispatch(&corev1.Event{
		NowMs: 1000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountSecurityAction{
			AccountSecurityAction: &corev1.AccountSecurityAction{
				Kind:    corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE,
				Subpage: corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW,
			},
		}}},
	})
	if sc.ui.SecSubpage != corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW {
		t.Fatalf("subpage = %v, want OVERVIEW", sc.ui.SecSubpage)
	}
	if sc.ui.SecSuccessNotice == nil {
		t.Fatal("expected SecSuccessNotice preserved when returning to OVERVIEW")
	}

	// Entering ROTATE_RECOVERY again clears the prior notice before starting a new rotation.
	c.Dispatch(&corev1.Event{
		NowMs: 1100,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountSecurityAction{
			AccountSecurityAction: &corev1.AccountSecurityAction{
				Kind:    corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE,
				Subpage: corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY,
			},
		}}},
	})
	if sc.ui.SecSuccessNotice != nil {
		t.Fatalf("expected SecSuccessNotice cleared when entering ROTATE_RECOVERY, got %+v", sc.ui.SecSuccessNotice)
	}
}

func TestExternalSecurityActionAndInternalUIWorkflowActionIDsStayDisjoint(t *testing.T) {
	c := New()
	recBytes, devEdPub, devXPub, _, _ := bootstrapCoreToReady(t, c, "https://acct-a.example.com", "en", 10_000)
	c.m.sync.SecurityEngine().SetAuthToken("secret-token-acct-a", 10_000+7*86_400_000)

	// Shell SecurityClient starts an async SyncNow at ActionId=1 (which emits RelayRpc and stays in flight).
	extBatch := c.Dispatch(&corev1.Event{
		NowMs: 10_100,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityAction{
			SecurityAction: &corev1.SecurityWorkflowActionEvent{
				ActionId: 1,
				Action:   &corev1.SecurityWorkflowActionEvent_SyncNow{SyncNow: &corev1.SecuritySyncNowAction{Touch: true}},
			},
		}}},
	})
	for _, eff := range extBatch.Effects {
		if eff.GetSecurity().GetSecurityWorkflowResult() != nil {
			t.Fatalf("async external SyncNow should not settle immediately: %+v", eff)
		}
	}
	// While ActionId=1 is in flight for the shell, an internal app UI workflow runs its first op
	// and settles its storage read. It must allocate in [internalSecActionBase, ...) and never
	// steal the shell's emitEffect[1] slot.
	uiBatch := c.Dispatch(&corev1.Event{
		NowMs: 10_200,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{
			ExitRequest: &corev1.ExitRequestAction{
				Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT,
				Server: "https://acct-a.example.com",
			},
		}}},
	})
	check1 := findStorageEffect(uiBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if check1 == nil {
		t.Fatal("expected READ_BOOTSTRAP for CheckExitAdvice")
	}
	settledUI := c.Dispatch(&corev1.Event{
		NowMs: 10_205,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:        check1.OpId,
				HasDeviceEd: true,
				DeviceEdPub: devEdPub,
				HasDeviceX:  true,
				DeviceXPub:  devXPub,
				Entries: []*corev1.SecurityStorageEntry{{
					Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
					Key:      "record",
					Revision: "1",
					Data:     recBytes,
				}},
			},
		}}},
	})
	for _, eff := range settledUI.Effects {
		if r := eff.GetSecurity().GetSecurityWorkflowResult(); r != nil {
			t.Fatalf("internal UI workflow leaked SecurityWorkflowResultEffect: %+v", r)
		}
	}
	if exView := mustViewExitConfirm(t, c); exView.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM {
		t.Fatalf("internal UI workflow callback did not settle ExitConfirm: step=%v", exView.Step)
	}
	if !c.m.sync.SecurityEngine().HasPendingEffectRoute(1) {
		t.Fatal("expected external ActionId=1 emitEffect slot to remain intact")
	}
}

func TestSeedDemoWorldDrivesAppRootStageReadyAndRemoved(t *testing.T) {
	c := New()
	if got := mustViewAppRoot(t, c).Stage; got != corev1.AppRootStage_APP_ROOT_STAGE_LOADING {
		t.Fatalf("initial stage = %v, want LOADING", got)
	}

	c.Dispatch(&corev1.Event{
		NowMs: 1_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "me",
					AuthorityDeviceId: "me",
					TrustedClientIds:  []string{"me"},
				},
			},
		}}},
	})
	ar1 := mustViewAppRoot(t, c)
	if ar1.Stage != corev1.AppRootStage_APP_ROOT_STAGE_READY || ar1.DeviceId != "me" || !ar1.IsManager {
		t.Fatalf("ready demo AppRoot = %+v", ar1)
	}

	c.Dispatch(&corev1.Event{
		NowMs: 2_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          false,
					Removed:           true,
					SelfDeviceId:      "me",
					AuthorityDeviceId: "android",
				},
			},
		}}},
	})
	ar2 := mustViewAppRoot(t, c)
	if ar2.Stage != corev1.AppRootStage_APP_ROOT_STAGE_REMOVED || ar2.GetRemoved() == nil || !ar2.GetRemoved().GetRemovalVerified() {
		t.Fatalf("removed demo AppRoot = %+v", ar2)
	}
}

func TestExitPushUnregisterCoreRelayRpcModes(t *testing.T) {
	triggerExitExec := func(t *testing.T, mode corev1.ExitPushUnregisterMode) (*Core, *corev1.EffectBatch) {
		t.Helper()
		c := New()
		recBytes, devEdPub, devXPub, _, _ := bootstrapCoreToReady(t, c, "https://acct-push.example.com", "en", 10_000)
		c.clientCfg.exitPushUnregisterMode = mode
		c.m.sync.SecurityEngine().SetAuthToken("tok-push", 10_000+7*86_400_000)

		reqBatch := c.Dispatch(&corev1.Event{
			NowMs: 10_100,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{
				ExitRequest: &corev1.ExitRequestAction{
					Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT,
					Server: "https://acct-push.example.com",
				},
			}}},
		})
		st1 := findStorageEffect(reqBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		c.Dispatch(&corev1.Event{
			NowMs: 10_105,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{
					OpId: st1.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
					Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
				},
			}}},
		})
		confBatch := c.Dispatch(&corev1.Event{
			NowMs: 10_110,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{
				ExitConfirm: &corev1.ExitConfirmAction{Confirm: true},
			}}},
		})
		st2 := findStorageEffect(confBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		execBatch := c.Dispatch(&corev1.Event{
			NowMs: 10_115,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{
					OpId: st2.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
					Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
				},
			}}},
		})
		return c, execBatch
	}

	t.Run("WEB_PUSH waits for both SetPushSubscription RPC and local PushUnregistered", func(t *testing.T) {
		c, execBatch := triggerExitExec(t, corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_WEB_PUSH)
		pushEff := findUnregisterPushEffect(execBatch)
		if pushEff == nil || pushEff.OpId == 0 {
			t.Fatalf("expected local-only UnregisterPushOnExitEffect, got %+v", pushEff)
		}
		var rpcEff *corev1.RelayRpcEffect
		for _, eff := range execBatch.Effects {
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_SUBSCRIPTION {
				rpcEff = r
				break
			}
		}
		if rpcEff == nil {
			t.Fatalf("expected RelayRpcEffect(SET_PUSH_SUBSCRIPTION), got %+v", execBatch.Effects)
		}
		if rpcEff.Server != "https://acct-push.example.com" || rpcEff.AuthToken != "tok-push" || rpcEff.TimeoutMs <= 0 {
			t.Fatalf("unexpected RPC metadata: %+v", rpcEff)
		}
		var req v1.SetPushSubscriptionRequest
		if err := proto.Unmarshal(rpcEff.RequestBytes, &req); err != nil || req.SubscriptionJson != "" || len(req.Kinds) != 0 {
			t.Fatalf("expected empty SetPushSubscriptionRequest, err=%v req=%+v", err, &req)
		}

		// Local unregister finishes first -> must still wait for relay RPC before ClearSecurity.
		b1 := c.Dispatch(&corev1.Event{
			NowMs: 10_120,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{
				PushUnregistered: &corev1.PushUnregisteredEvent{OpId: pushEff.OpId},
			}}},
		})
		if findStorageEffect(b1, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) != nil {
			t.Fatal("must not clear security before exit push RPC completes")
		}

		// Relay RPC finishes -> proceeds to ClearSecurity.
		b2 := c.Dispatch(&corev1.Event{
			NowMs: 10_125,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: rpcEff.OpId, HttpStatus: 200},
			}}},
		})
		if findStorageEffect(b2, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) == nil {
			t.Fatal("expected CLEAR_ALL once both local push unregister and relay RPC complete")
		}
	})

	t.Run("FCM sends SetPushTarget(PUSH_TYPE_FCM) and tolerates RPC failure", func(t *testing.T) {
		c, execBatch := triggerExitExec(t, corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_FCM)
		pushEff := findUnregisterPushEffect(execBatch)
		if pushEff == nil || pushEff.OpId == 0 {
			t.Fatalf("expected UnregisterPushOnExitEffect, got %+v", pushEff)
		}
		var rpcEff *corev1.RelayRpcEffect
		for _, eff := range execBatch.Effects {
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_TARGET {
				rpcEff = r
				break
			}
		}
		if rpcEff == nil {
			t.Fatalf("expected RelayRpcEffect(SET_PUSH_TARGET), got %+v", execBatch.Effects)
		}
		var req v1.SetPushTargetRequest
		if err := proto.Unmarshal(rpcEff.RequestBytes, &req); err != nil {
			t.Fatalf("unmarshal SetPushTargetRequest: %v", err)
		}
		if req.Type != v1.PushType_PUSH_TYPE_FCM || req.Target != "" || len(req.Kinds) != 0 {
			t.Fatalf("unexpected SetPushTargetRequest: %+v", &req)
		}

		// RPC fails with network error -> best-effort still completes RPC half.
		b1 := c.Dispatch(&corev1.Event{
			NowMs: 10_120,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:               rpcEff.OpId,
					TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
				},
			}}},
		})
		if findStorageEffect(b1, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) != nil {
			t.Fatal("must still wait for local PushUnregisteredEvent")
		}
		b2 := c.Dispatch(&corev1.Event{
			NowMs: 10_125,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{
				PushUnregistered: &corev1.PushUnregisteredEvent{OpId: pushEff.OpId},
			}}},
		})
		if findStorageEffect(b2, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) == nil {
			t.Fatal("expected CLEAR_ALL after failed best-effort RPC + local PushUnregisteredEvent")
		}
	})

	t.Run("Timeout cancels in-flight exit push RPC and proceeds to ClearSecurity", func(t *testing.T) {
		c, execBatch := triggerExitExec(t, corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_WEB_PUSH)
		var rpcOpID, timerID uint64
		for _, eff := range execBatch.Effects {
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_SUBSCRIPTION {
				rpcOpID = r.OpId
			}
			if te := eff.GetLifecycle().GetScheduleTimer(); te != nil && te.Key == exitPushUnregisterTimerKey {
				timerID = te.TimerId
			}
		}
		if rpcOpID == 0 || timerID == 0 {
			t.Fatalf("missing rpcOpID=%d or timerID=%d", rpcOpID, timerID)
		}
		b := c.Dispatch(&corev1.Event{
			NowMs: 14_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: exitPushUnregisterTimerKey, TimerId: timerID,
				},
			}}},
		})
		var canceled bool
		for _, eff := range b.Effects {
			if rc := eff.GetTransport().GetRelayRpcCancel(); rc != nil && rc.OpId == rpcOpID {
				canceled = true
			}
		}
		if !canceled {
			t.Fatal("expected RelayRpcCancelEffect on exit push unregister timeout")
		}
		if findStorageEffect(b, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) == nil {
			t.Fatal("expected CLEAR_ALL after exit push unregister timeout")
		}
	})

	t.Run("LOCAL_ONLY skips relay RPC", func(t *testing.T) {
		c, execBatch := triggerExitExec(t, corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_LOCAL_ONLY)
		pushEff := findUnregisterPushEffect(execBatch)
		if pushEff == nil || pushEff.OpId == 0 {
			t.Fatalf("expected UnregisterPushOnExitEffect, got %+v", pushEff)
		}
		for _, eff := range execBatch.Effects {
			if r := eff.GetTransport().GetRelayRpc(); r != nil {
				t.Fatalf("LOCAL_ONLY must not emit RelayRpcEffect, got %+v", r)
			}
		}
		b := c.Dispatch(&corev1.Event{
			NowMs: 10_125,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{
				PushUnregistered: &corev1.PushUnregisteredEvent{OpId: pushEff.OpId},
			}}},
		})
		if findStorageEffect(b, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) == nil {
			t.Fatal("expected CLEAR_ALL immediately after local PushUnregisteredEvent in LOCAL_ONLY mode")
		}
	})
}

// F5: Offline/cold-start exit when CachedAuthToken() == "" in WEB_PUSH/FCM mode
// must still emit local UnregisterPushOnExitEffect immediately so local push
// subscriptions are cleaned up even when WorkflowSyncNow times out after 3s.
func TestExitOfflineNoCachedTokenStillEmitsLocalUnregisterPush(t *testing.T) {
	for _, mode := range []corev1.ExitPushUnregisterMode{
		corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_WEB_PUSH,
		corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_FCM,
	} {
		t.Run(mode.String(), func(t *testing.T) {
			c := New()
			recBytes, devEdPub, devXPub, _, _ := bootstrapCoreToReady(t, c, "https://acct-a.example.com", "en", 60_000)
			c.clientCfg.exitPushUnregisterMode = mode
			if tok := c.m.sync.SecurityEngine().CachedAuthToken(); tok != "" {
				t.Fatalf("expected empty initial cached token, got %q", tok)
			}

			reqBatch := c.Dispatch(&corev1.Event{
				NowMs:  60_100,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{ExitRequest: &corev1.ExitRequestAction{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT}}}},
			})
			st1 := findStorageEffect(reqBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
			c.Dispatch(&corev1.Event{
				NowMs: 60_110,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
					OpId: st1.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
					Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
				}}}},
			})
			confBatch := c.Dispatch(&corev1.Event{
				NowMs:  60_200,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: true}}}},
			})
			st2 := findStorageEffect(confBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
			execBatch := c.Dispatch(&corev1.Event{
				NowMs: 60_210,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
					OpId: st2.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
					Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
				}}}},
			})

			pushEff := findUnregisterPushEffect(execBatch)
			if pushEff == nil || pushEff.OpId == 0 {
				t.Fatalf("F5: expected immediate local UnregisterPushOnExitEffect when CachedAuthToken is empty, got %+v", execBatch.Effects)
			}
			var timerEff *corev1.ScheduleTimerEffect
			for _, eff := range execBatch.Effects {
				if te := eff.GetLifecycle().GetScheduleTimer(); te != nil && te.Key == exitPushUnregisterTimerKey {
					timerEff = te
				}
			}
			if timerEff == nil {
				t.Fatal("expected exit push unregister 3s timer")
			}

			// Shell acks local push unregister while WorkflowSyncNow is still stuck offline:
			// Core must wait for WorkflowSyncNow (bounded by 3s timer), not clear early.
			bAck := c.Dispatch(&corev1.Event{
				NowMs: 60_220,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{
					PushUnregistered: &corev1.PushUnregisteredEvent{OpId: pushEff.OpId},
				}}},
			})
			if findStorageEffect(bAck, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) != nil {
				t.Fatal("must keep waiting for WorkflowSyncNow until 3s timer fires")
			}

			// 3s timer fires -> proceeds to ClearSecurity (with local push already unregistered).
			bTimeout := c.Dispatch(&corev1.Event{
				NowMs: 63_210,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
					TimerFired: &corev1.TimerFiredEvent{TimerId: timerEff.TimerId, Kind: timerEff.Kind, Key: timerEff.Key},
				}}},
			})
			if findStorageEffect(bTimeout, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) == nil {
				t.Fatal("expected CLEAR_ALL after 3s timeout")
			}
		})
	}
}

// 2.4-3: If ClearSecurity fails during exit and user clicks ExitConfirm again to retry,
// the retry runs a fresh push unregister + ClearSecurity chain cleanly.
func TestExitClearSecurityFailureRetryStillUnregistersPush(t *testing.T) {
	c := New()
	recBytes, devEdPub, devXPub, _, _ := bootstrapCoreToReady(t, c, "https://acct-a.example.com", "en", 70_000)
	c.clientCfg.exitPushUnregisterMode = corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_LOCAL_ONLY

	reqBatch := c.Dispatch(&corev1.Event{
		NowMs:  70_100,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{ExitRequest: &corev1.ExitRequestAction{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT}}}},
	})
	st1 := findStorageEffect(reqBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	c.Dispatch(&corev1.Event{
		NowMs: 70_110,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId: st1.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
			Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
		}}}},
	})
	conf1 := c.Dispatch(&corev1.Event{
		NowMs:  70_200,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: true}}}},
	})
	st2 := findStorageEffect(conf1, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	exec1 := c.Dispatch(&corev1.Event{
		NowMs: 70_210,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId: st2.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
			Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
		}}}},
	})
	push1 := findUnregisterPushEffect(exec1)
	if push1 == nil {
		t.Fatal("expected first UnregisterPushOnExitEffect")
	}
	clear1Batch := c.Dispatch(&corev1.Event{
		NowMs:  70_220,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{PushUnregistered: &corev1.PushUnregisteredEvent{OpId: push1.OpId}}}},
	})
	clear1 := findStorageEffect(clear1Batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL)
	if clear1 == nil {
		t.Fatal("expected first CLEAR_ALL")
	}
	// Fail ClearSecurity -> ExitConfirm enters FAILED step.
	c.Dispatch(&corev1.Event{
		NowMs: 70_230,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId: clear1.OpId, Error: "disk locked",
		}}}},
	})
	if v := mustViewExitConfirm(t, c); v.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED {
		t.Fatalf("expected FAILED step after ClearSecurity failure, got %v", v.Step)
	}

	// User retries ExitConfirm -> must re-emit UnregisterPushOnExitEffect and then CLEAR_ALL.
	conf2 := c.Dispatch(&corev1.Event{
		NowMs:  70_300,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{ExitConfirm: &corev1.ExitConfirmAction{Confirm: true}}}},
	})
	st3 := findStorageEffect(conf2, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	exec2 := c.Dispatch(&corev1.Event{
		NowMs: 70_310,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{
			OpId: st3.OpId, HasDeviceEd: true, DeviceEdPub: devEdPub, HasDeviceX: true, DeviceXPub: devXPub,
			Entries: []*corev1.SecurityStorageEntry{{Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: recBytes}},
		}}}},
	})
	push2 := findUnregisterPushEffect(exec2)
	if push2 == nil || push2.OpId == push1.OpId {
		t.Fatalf("expected fresh UnregisterPushOnExitEffect on retry, got %+v", push2)
	}
	clear2Batch := c.Dispatch(&corev1.Event{
		NowMs:  70_320,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{PushUnregistered: &corev1.PushUnregisteredEvent{OpId: push2.OpId}}}},
	})
	if findStorageEffect(clear2Batch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) == nil {
		t.Fatal("expected second CLEAR_ALL on retry")
	}
}

func TestBuildExitConfirmProjectionTable(t *testing.T) {
	cases := []struct {
		name           string
		exit           screens.SecurityExitState
		wantShow       bool
		wantConfirm    bool
		wantDismiss    bool
		wantTitleKey   string
		wantConfirmKey string
		wantBodyKey    string
		wantBodyJoin   bool
	}{
		{
			name: "closed",
			exit: screens.SecurityExitState{Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED},
		},
		{
			name:           "checking_leave_hides_dialog_and_blocks_confirm",
			exit:           screens.SecurityExitState{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT, Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING},
			wantShow:       false,
			wantConfirm:    false,
			wantDismiss:    true,
			wantTitleKey:   text.KeySecurityExitAndDeleteLocalKeys,
			wantConfirmKey: text.KeySecurityExiting,
			wantBodyKey:    text.KeySecurityVerifyingManagementIdentityAndUnfinishedSecurityOperations,
		},
		{
			name:           "awaiting_leave_only_manager",
			exit:           screens.SecurityExitState{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT, Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM, Risk: screens.ExitRiskOnlyManager},
			wantShow:       true,
			wantConfirm:    true,
			wantDismiss:    true,
			wantTitleKey:   text.KeySecurityExitAndDeleteLocalKeys,
			wantConfirmKey: text.KeySecurityExit,
			wantBodyKey:    text.KeySecurityThisDeviceIsTheOnlyManagingClientTransferManagement,
		},
		{
			name:           "awaiting_rejoin_only_manager_joins_cache_note",
			exit:           screens.SecurityExitState{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_REJOIN_PAIRING, Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM, Risk: screens.ExitRiskOnlyManager},
			wantShow:       true,
			wantConfirm:    true,
			wantDismiss:    true,
			wantTitleKey:   text.KeySecurityDeleteLocalKeysAndRejoin,
			wantConfirmKey: text.KeySecurityRejoin,
			wantBodyJoin:   true,
		},
		{
			name:           "awaiting_setup_reset",
			exit:           screens.SecurityExitState{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_SETUP_RESET, Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM, Risk: screens.ExitRiskCorruptForceReset},
			wantShow:       true,
			wantConfirm:    true,
			wantDismiss:    true,
			wantTitleKey:   text.KeySecurityExitAndStartOverAsk,
			wantConfirmKey: text.KeySecurityConfirmExit,
			wantBodyKey:    text.KeySecurityTheLocalAccountUnfinishedRegistrationAndSecurityOperationsWill,
		},
		{
			name:           "executing_locks_dialog_open",
			exit:           screens.SecurityExitState{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_SETUP_RESET, Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING, Risk: screens.ExitRiskOrdinaryMember},
			wantShow:       true,
			wantConfirm:    false,
			wantDismiss:    false,
			wantTitleKey:   text.KeySecurityExitAndStartOverAsk,
			wantConfirmKey: text.KeySecurityExiting,
			wantBodyKey:    text.KeySecurityExitingDeletesLocalKeysYouWillNeedToPair,
		},
		{
			name:           "failed_shows_retry_and_allows_dismiss",
			exit:           screens.SecurityExitState{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT, Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED, ErrorText: text.Plain("disk locked")},
			wantShow:       true,
			wantConfirm:    true,
			wantDismiss:    true,
			wantTitleKey:   text.KeySecurityExitAndDeleteLocalKeys,
			wantConfirmKey: text.KeyCommonRetry,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vm := screens.BuildExitConfirm(&screens.SecurityUIState{Exit: tc.exit})
			if vm.ShowDialog != tc.wantShow || vm.CanConfirm != tc.wantConfirm || vm.CanDismiss != tc.wantDismiss {
				t.Fatalf("flags = (show=%v confirm=%v dismiss=%v), want (%v %v %v)", vm.ShowDialog, vm.CanConfirm, vm.CanDismiss, tc.wantShow, tc.wantConfirm, tc.wantDismiss)
			}
			if tc.wantTitleKey != "" && vm.GetTitle().GetKey() != tc.wantTitleKey {
				t.Fatalf("title = %+v, want key %q", vm.GetTitle(), tc.wantTitleKey)
			}
			if tc.wantConfirmKey != "" && vm.GetConfirmLabel().GetKey() != tc.wantConfirmKey {
				t.Fatalf("confirm_label = %+v, want key %q", vm.GetConfirmLabel(), tc.wantConfirmKey)
			}
			if tc.wantBodyKey != "" && vm.GetWarningBody().GetKey() != tc.wantBodyKey {
				t.Fatalf("warning_body = %+v, want key %q", vm.GetWarningBody(), tc.wantBodyKey)
			}
			if tc.wantBodyJoin {
				parts := vm.GetWarningBody().GetJoin()
				if len(parts) != 2 || vm.GetWarningBody().GetSeparatorLiteral() != "\n\n" ||
					parts[0].GetKey() != text.KeySecurityThisDeviceIsTheOnlyManagingClientTransferManagement ||
					parts[1].GetKey() != text.KeySecurityThisDeletesTheAccountKeysAndCacheOnThis {
					t.Fatalf("rejoin warning_body = %+v, want 2-part \\n\\n join with cache note", vm.GetWarningBody())
				}
			}
		})
	}
}

func TestBuildRemovedDeviceViewProjectionTable(t *testing.T) {
	cases := []struct {
		name         string
		verified     bool
		hasPending   bool
		busy         bool
		wantTitleKey string
		wantBodyKey  string
		wantRetry    bool
		wantVerify   bool
	}{
		{
			name:         "verified_no_pending",
			verified:     true,
			wantTitleKey: text.KeySettingsThisDeviceWasRemovedFromTheAccount,
			wantBodyKey:  text.KeySettingsSignedAccountStateConfirmsThisDeviceWasRemovedSessions,
			wantRetry:    false,
			wantVerify:   false,
		},
		{
			name:         "unverified_with_pending",
			verified:     false,
			hasPending:   true,
			wantTitleKey: text.KeySettingsCannotSignInToTheRelayRightNow,
			wantBodyKey:  text.KeySettingsTheDeviceMayHaveBeenRemovedTheServiceReset,
			wantRetry:    true,
			wantVerify:   true,
		},
		{
			name:         "unverified_pending_busy",
			verified:     false,
			hasPending:   true,
			busy:         true,
			wantTitleKey: text.KeySettingsCannotSignInToTheRelayRightNow,
			wantBodyKey:  text.KeySettingsTheDeviceMayHaveBeenRemovedTheServiceReset,
			wantRetry:    true,
			wantVerify:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := &corev1.SecurityWorkflowStatus{Server: "https://ra.example.com"}
			if tc.hasPending {
				st.PendingOp = &corev1.SecurityPendingOpSummary{Kind: "state"}
			}
			vm := screens.BuildAppRoot(&screens.SecurityUIState{
				Stage:             corev1.AppRootStage_APP_ROOT_STAGE_REMOVED,
				RemovalVerified:   tc.verified,
				RemovedVerifyBusy: tc.busy,
				Status:            st,
			}).GetRemoved()
			if vm.GetTitle().GetKey() != tc.wantTitleKey || vm.GetBody().GetKey() != tc.wantBodyKey {
				t.Fatalf("copy = (%+v, %+v), want (%q, %q)", vm.GetTitle(), vm.GetBody(), tc.wantTitleKey, tc.wantBodyKey)
			}
			if vm.CanRetryLogin != tc.wantRetry || vm.CanVerifyPending != tc.wantVerify || vm.HasPendingOp != tc.hasPending {
				t.Fatalf("flags = (retry=%v verify=%v pending=%v), want (%v %v %v)", vm.CanRetryLogin, vm.CanVerifyPending, vm.HasPendingOp, tc.wantRetry, tc.wantVerify, tc.hasPending)
			}
			wantLabel := ""
			if tc.hasPending {
				wantLabel = text.KeySettingsVerifyAndContinueSecurityOperation
			}
			if vm.GetVerifyPendingLabel().GetKey() != wantLabel {
				t.Fatalf("verify_pending_label = %+v, want %q", vm.GetVerifyPendingLabel(), wantLabel)
			}
		})
	}
}

func TestJoinPendingRegistrationSubmitAndPrimaryAction(t *testing.T) {
	// 1. ViewModel enables primary submit with Retry label when pendingRegistration is active.
	ob := screens.BuildOnboarding(&screens.SecurityUIState{
		Mode:                    corev1.OnboardingMode_ONBOARDING_MODE_JOIN,
		JoinStep:                corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM,
		JoinPendingRegistration: true,
		JoinServerInput:         "https://ra.example.com",
	})
	if !ob.Join.CanSubmit || ob.Join.GetPrimaryActionLabel().GetKey() != text.KeyCommonRetry {
		t.Fatalf("pendingRegistration form: canSubmit=%v label=%+v, want true / common.retry", ob.Join.CanSubmit, ob.Join.GetPrimaryActionLabel())
	}

	obBusy := screens.BuildOnboarding(&screens.SecurityUIState{
		Mode:                    corev1.OnboardingMode_ONBOARDING_MODE_JOIN,
		JoinStep:                corev1.JoinPairingStep_JOIN_PAIRING_STEP_WORKING,
		JoinPendingRegistration: true,
		JoinBusy:                true,
	})
	if obBusy.Join.CanSubmit || obBusy.Join.GetPrimaryActionLabel().GetKey() != text.KeySecurityProcessing {
		t.Fatalf("pendingRegistration busy: canSubmit=%v label=%+v, want false / security.processing", obBusy.Join.CanSubmit, obBusy.Join.GetPrimaryActionLabel())
	}

	// 2. Submitting non-empty link / code / server while pendingRegistration=true must NOT silently discard input;
	// Core keeps the pending registration intact and displays FinishCurrentOpFirst banner.
	c := New()
	sc := c.m.ensureSec()
	sc.ui.Initialized = true
	sc.ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING
	sc.ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_JOIN
	sc.ui.JoinStep = corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM
	sc.ui.JoinPendingRegistration = true
	sc.ui.JoinServerInput = "https://ra.example.com"

	nonEmptyInputs := []struct {
		name string
		act  *corev1.OnboardingJoinSubmitAction
	}{
		{name: "raw_link", act: &corev1.OnboardingJoinSubmitAction{RawLink: "https://ra.example.com/#pair=12345678"}},
		{name: "code_input", act: &corev1.OnboardingJoinSubmitAction{CodeInput: "12345678"}},
		{name: "server_input", act: &corev1.OnboardingJoinSubmitAction{ServerInput: "https://other.example.com"}},
	}
	for i, tc := range nonEmptyInputs {
		sc.ui.JoinBanner = screens.SecurityBannerState{}
		batch := c.Dispatch(&corev1.Event{
			NowMs: int64(1900 + i),
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingJoinSubmit{
				OnboardingJoinSubmit: tc.act,
			}}},
		})
		v := mustViewOnboarding(t, c).Join
		if v.Step != corev1.JoinPairingStep_JOIN_PAIRING_STEP_FORM || v.Busy {
			t.Fatalf("%s: expected to remain in FORM (not resume), got step=%v busy=%v", tc.name, v.Step, v.Busy)
		}
		if !v.GetBanner().GetVisible() || v.GetBanner().GetText().GetKey() != text.KeySecurityFinishTheCurrentSecurityOperationFirst {
			t.Fatalf("%s: expected FinishCurrentOpFirst banner, got %+v", tc.name, v.GetBanner())
		}
		for _, eff := range batch.GetEffects() {
			if eff.GetTransport().GetRelayRpc() != nil {
				t.Fatalf("%s: unexpected relay RPC emitted on blocked non-empty submit", tc.name)
			}
		}
	}

	// 3. Dispatching empty OnboardingJoinSubmitAction while pendingRegistration=true clears banner and resumes pending registration.
	c.Dispatch(&corev1.Event{
		NowMs: 2000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingJoinSubmit{
			OnboardingJoinSubmit: &corev1.OnboardingJoinSubmitAction{},
		}}},
	})
	after := mustViewOnboarding(t, c).Join
	if after.Step != corev1.JoinPairingStep_JOIN_PAIRING_STEP_WORKING {
		t.Fatalf("expected WORKING after submitting empty pendingRegistration retry, got step=%v busy=%v", after.Step, after.Busy)
	}
	if after.GetBanner().GetText().GetKey() == text.KeySecurityFinishTheCurrentSecurityOperationFirst {
		t.Fatalf("expected previous FinishCurrentOpFirst banner to clear on empty retry, got %+v", after.GetBanner())
	}
}

func TestEmergencyRecoveryProjectionAndAtomicConfirmChain(t *testing.T) {
	pendingUnsaved := &corev1.SecurityWorkflowStatus{
		PendingOp: &corev1.SecurityPendingOpSummary{Kind: "recovery", Signed: true, CodeSaved: false, Server: "https://ra.example.com"},
	}
	pendingSaved := &corev1.SecurityWorkflowStatus{
		PendingOp: &corev1.SecurityPendingOpSummary{Kind: "recovery", Signed: true, CodeSaved: true, Server: "https://ra.example.com"},
	}
	cases := []struct {
		name           string
		ui             screens.SecurityUIState
		wantConfirm    bool
		wantPrimary    corev1.OnboardingRecoveryActionKind
		wantCanPrimary bool
		wantSecondary  corev1.OnboardingRecoveryActionKind
		wantLabelKey   string
		wantBackupKey  string
		wantStatusKey  string
		wantTone       corev1.SecurityBannerTone
		wantNewCode    string
		wantNeedsOld   bool
	}{
		{
			name: "form_ready",
			ui: screens.SecurityUIState{
				Mode:           corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY,
				RecPhase:       corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_FORM,
				RecServerInput: "https://ra.example.com",
			},
			wantPrimary:    corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_PREPARE,
			wantCanPrimary: true,
			wantLabelKey:   text.KeySecurityPrepareRecovery,
			wantStatusKey:  text.KeySecurityAfterSubmissionWait48HoursTheCurrentManagingClient,
			wantNeedsOld:   true,
		},
		{
			name: "new_code_must_be_kept_before_the_request_goes_out",
			ui: screens.SecurityUIState{
				Mode:       corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY,
				RecPhase:   corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_SUBMITTED_WAITING,
				RecNewCode: "NEW-CODE-1234",
				Status:     pendingUnsaved,
			},
			wantConfirm:    true,
			wantPrimary:    corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT,
			wantCanPrimary: false,
			wantLabelKey:   text.KeySecuritySubmitRecoveryRequest,
			wantBackupKey:  text.KeySecurityRecoveryNewCodeSaveAndVetoNotice,
			wantNewCode:    "NEW-CODE-1234",
		},
		{
			name: "kept_and_not_with_the_relay_yet",
			ui: screens.SecurityUIState{
				Mode:     corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY,
				RecPhase: corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_SUBMITTED_WAITING,
				Status:   pendingSaved,
			},
			wantPrimary:    corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT,
			wantCanPrimary: true,
			wantLabelKey:   text.KeySecuritySubmitRecoveryRequest,
			wantBackupKey:  text.KeySecurityAndroidNewRecoveryCodeConfirmedSavedOffline,
			wantStatusKey:  text.KeySecurityRecoveryRequestNotSubmittedYet,
			wantTone:       corev1.SecurityBannerTone_SECURITY_BANNER_TONE_WARN,
		},
		{
			name: "submitted_names_the_time_and_checks_progress",
			ui: screens.SecurityUIState{
				Mode:       corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY,
				RecPhase:   corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_SUBMITTED_WAITING,
				RecReadyMs: 200_000_000,
				Status:     pendingSaved,
			},
			wantPrimary:    corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT,
			wantCanPrimary: true,
			wantLabelKey:   text.KeySecurityCheckRecoveryProgress,
			wantBackupKey:  text.KeySecurityAndroidNewRecoveryCodeConfirmedSavedOffline,
			wantStatusKey:  text.KeySecurityRecoveryRequestPendingEligibleAt,
		},
		{
			name: "new_code_not_said_to_be_kept_blocks_complete",
			ui: screens.SecurityUIState{
				Mode:         corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY,
				RecPhase:     corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE,
				RecNewCode:   "NEW-CODE-1234",
				RecCodeSaved: false,
				Status:       pendingUnsaved,
			},
			wantConfirm:    true,
			wantPrimary:    corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE,
			wantCanPrimary: false,
			wantLabelKey:   text.KeySecurityCompleteRecovery,
			wantSecondary:  corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT,
			wantStatusKey:  text.KeySecurityAndroidRecoveryCanNowBeCompleted,
			wantBackupKey:  text.KeySecurityRecoveryNewCodeSaveAndVetoNotice,
			wantNewCode:    "NEW-CODE-1234",
		},
		{
			name: "checked_in_memory_enables_complete",
			ui: screens.SecurityUIState{
				Mode:         corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY,
				RecPhase:     corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE,
				RecNewCode:   "NEW-CODE-1234",
				RecCodeSaved: true,
				Status:       pendingUnsaved,
			},
			wantConfirm:    true,
			wantPrimary:    corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE,
			wantCanPrimary: true,
			wantLabelKey:   text.KeySecurityCompleteRecovery,
			wantSecondary:  corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT,
			wantStatusKey:  text.KeySecurityAndroidRecoveryCanNowBeCompleted,
			wantBackupKey:  text.KeySecurityRecoveryNewCodeSaveAndVetoNotice,
			wantNewCode:    "NEW-CODE-1234",
		},
		{
			name: "persisted_code_saved_hides_confirm_and_enables_complete",
			ui: screens.SecurityUIState{
				Mode:       corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY,
				RecPhase:   corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE,
				RecNewCode: "NEW-CODE-1234",
				Status:     pendingSaved,
			},
			wantConfirm:    false,
			wantPrimary:    corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE,
			wantCanPrimary: true,
			wantLabelKey:   text.KeySecurityCompleteRecovery,
			wantSecondary:  corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT,
			wantStatusKey:  text.KeySecurityAndroidRecoveryCanNowBeCompleted,
			wantBackupKey:  text.KeySecurityAndroidNewRecoveryCodeConfirmedSavedOffline,
			wantNewCode:    "NEW-CODE-1234",
		},
		{
			name: "restarted_without_code_allows_complete_with_warning",
			ui: screens.SecurityUIState{
				Mode:     corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY,
				RecPhase: corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE,
				Status:   pendingUnsaved,
			},
			wantConfirm:    false,
			wantPrimary:    corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE,
			wantCanPrimary: true,
			wantLabelKey:   text.KeySecurityCompleteRecovery,
			wantSecondary:  corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT,
			wantStatusKey:  text.KeySecurityAndroidRecoveryCanNowBeCompleted,
			wantBackupKey:  text.KeySecurityTheOriginalRecoveryDraftIsPreservedTheNewRecovery,
		},
		{
			name: "rejected_hides_invalidated_new_code_and_explains_invalidated_code_and_next_step",
			ui: screens.SecurityUIState{
				Mode:       corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY,
				RecPhase:   corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_REJECTED,
				RecNewCode: "VETOED-CODE",
				Status:     pendingUnsaved,
			},
			wantConfirm:    false,
			wantPrimary:    corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_DISCARD_REJECTED,
			wantCanPrimary: true,
			wantLabelKey:   text.KeySecurityApplyAgain,
			wantStatusKey:  text.KeySecurityRecoveryRejectedNewCodeInvalid,
			wantTone:       corev1.SecurityBannerTone_SECURITY_BANNER_TONE_ERROR,
			wantNewCode:    "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := screens.BuildOnboarding(&tc.ui).GetRecovery()
			if rec.NeedsCodeConfirm != tc.wantConfirm {
				t.Fatalf("NeedsCodeConfirm = %v, want %v", rec.NeedsCodeConfirm, tc.wantConfirm)
			}
			if rec.PrimaryAction != tc.wantPrimary || rec.CanPrimaryAction != tc.wantCanPrimary {
				t.Fatalf("primary = (%v, %v), want (%v, %v)", rec.PrimaryAction, rec.CanPrimaryAction, tc.wantPrimary, tc.wantCanPrimary)
			}
			if rec.GetPrimaryActionLabel().GetKey() != tc.wantLabelKey {
				t.Fatalf("primary_action_label = %+v, want %q", rec.GetPrimaryActionLabel(), tc.wantLabelKey)
			}
			if rec.SecondaryAction != tc.wantSecondary {
				t.Fatalf("secondary = %v, want %v", rec.SecondaryAction, tc.wantSecondary)
			}
			if rec.GetBackupStatusText().GetKey() != tc.wantBackupKey {
				t.Fatalf("backup_status_text = %+v, want %q", rec.GetBackupStatusText(), tc.wantBackupKey)
			}
			if rec.GetStatusHintText().GetKey() != tc.wantStatusKey {
				t.Fatalf("status_hint_text = %+v, want %q", rec.GetStatusHintText(), tc.wantStatusKey)
			}
			if want := max(tc.wantTone, corev1.SecurityBannerTone_SECURITY_BANNER_TONE_INFO); rec.StatusTone != want {
				t.Fatalf("status_tone = %v, want %v", rec.StatusTone, want)
			}
			if rec.NewRecoveryCode != tc.wantNewCode {
				t.Fatalf("new_recovery_code = %q, want %q", rec.NewRecoveryCode, tc.wantNewCode)
			}
			if rec.NeedsOldCodeInput != tc.wantNeedsOld {
				t.Fatalf("needs_old_code_input = %v, want %v", rec.NeedsOldCodeInput, tc.wantNeedsOld)
			}
		})
	}

	// Single-click atomic chain: when new code is visible and checked in memory (not yet persisted),
	// dispatching REFRESH_OR_SUBMIT confirms code saved first and chains resume recovery automatically.
	c := New()
	sc := c.m.ensureSec()
	sc.ui.Initialized = true
	sc.ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING
	sc.ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_RECOVERY
	sc.ui.RecPhase = corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_SUBMITTED_WAITING
	sc.ui.RecNewCode = "NEW-CODE-1234"
	sc.ui.RecCodeSaved = false
	sc.ui.Status = pendingUnsaved

	// Unchecked -> REFRESH_OR_SUBMIT must be rejected (no busy transition).
	c.Dispatch(&corev1.Event{
		NowMs: 3000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingRecoveryAction{
			OnboardingRecoveryAction: &corev1.OnboardingRecoveryAction{Kind: corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT},
		}}},
	})
	if sc.ui.RecBusy {
		t.Fatal("REFRESH_OR_SUBMIT must be ignored when visible new recovery code has not been confirmed")
	}

	// Check box -> single REFRESH_OR_SUBMIT must trigger storage write for ConfirmRecoveryCodeSaved first.
	sc.ui.RecCodeSaved = true
	// Seed a real pending recovery op in the security engine so WorkflowConfirmRecoveryCodeSaved emits a storage write.
	recOpBytes, err := (&security.PersistedOperation{
		ID:       "rec-op-1",
		Kind:     security.PendingOpKindRecovery,
		Phase:    security.PendingOpPhasePrepared,
		Server:   "https://ra.example.com",
		MemberID: "dev-1",
		Revision: 1,
		Recovery: &security.PersistedRecoveryDraft{
			AccountID:  "acct-1",
			RecoveryID: "rec-1",
			Proof:      []byte{1, 2, 3},
		},
	}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	bootBatch := c.Dispatch(&corev1.Event{
		NowMs: 3010,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
			ClientInit: &corev1.ClientInitEvent{Platform: "web", Foreground: true, NetworkAvailable: true, DefaultServer: "https://ra.example.com"},
		}}},
	})
	bootSt := findStorageEffect(bootBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
	if bootSt == nil {
		t.Fatal("expected bootstrap read")
	}
	bootRes := c.Dispatch(&corev1.Event{
		NowMs: 3020,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId: bootSt.OpId,
				Entries: []*corev1.SecurityStorageEntry{{
					Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_OPERATION,
					Key:      "pending",
					Revision: "1",
					Data:     recOpBytes,
				}},
			},
		}}},
	})
	// Bootstrap auto-started ResumeRecovery; fail its RPC cleanly so opQueue & RecBusy settle.
	for _, eff := range bootRes.GetEffects() {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil {
			c.Dispatch(&corev1.Event{
				NowMs: 3025,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
					RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: rpc.OpId, HttpStatus: 503, DiagnosticMessage: "offline"},
				}}},
			})
		}
	}
	sc = c.m.ensureSec()
	sc.ui.RecPhase = corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_SUBMITTED_WAITING
	sc.ui.RecNewCode = "NEW-CODE-1234"
	sc.ui.RecCodeSaved = true
	sc.ui.Status = pendingUnsaved

	chainBatch := c.Dispatch(&corev1.Event{
		NowMs: 3030,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingRecoveryAction{
			OnboardingRecoveryAction: &corev1.OnboardingRecoveryAction{Kind: corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_REFRESH_OR_SUBMIT},
		}}},
	})
	writeEff := findStorageEffect(chainBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS)
	if writeEff == nil {
		t.Fatalf("expected ConfirmRecoveryCodeSaved storage WRITE_CAS on single REFRESH_OR_SUBMIT click, effects=%d", len(chainBatch.GetEffects()))
	}
	// Ack the ConfirmRecoveryCodeSaved write -> Core must chain WorkflowResumeRecovery (emitting a relay RPC!).
	afterWrite := c.Dispatch(&corev1.Event{
		NowMs: 3040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: writeEff.OpId, Revision: "2"},
		}}},
	})
	var sawResumeRPC bool
	for _, eff := range afterWrite.GetEffects() {
		if eff.GetTransport().GetRelayRpc() != nil {
			sawResumeRPC = true
			break
		}
	}
	if !sawResumeRPC {
		t.Fatal("expected WorkflowResumeRecovery relay RPC to chain automatically after ConfirmRecoveryCodeSaved")
	}

	// Helper to boot a Core with a valid pending recovery draft (ready for CompleteRecovery RPC).
	bootReadyRecovery := func(t *testing.T, phase corev1.SecurityRecoveryPhase) *Core {
		t.Helper()
		recBytes, _, _, _, _ := buildRealReadyBootstrap(t, "https://ra.example.com", 50_000)
		decoded, err := security.DecodePersistedRecord(recBytes)
		if err != nil {
			t.Fatal(err)
		}
		var secret [32]byte
		secret[0] = 7
		opBytes, err := (&security.PersistedOperation{
			ID:       "rec-op-complete",
			Kind:     security.PendingOpKindRecovery,
			Phase:    security.PendingOpPhasePrepared,
			Server:   "https://ra.example.com",
			MemberID: decoded.MemberID,
			Revision: 1,
			Recovery: &security.PersistedRecoveryDraft{
				AccountID:       decoded.Pin.Account,
				Domain:          decoded.Pin.Domain,
				Genesis:         decoded.Pin.Genesis,
				RecoveryID:      "rec-complete-1",
				TargetState:     decoded.States[0],
				Proof:           []byte{1, 2, 3},
				Secret:          secret[:],
				CompleteRequest: []byte{9, 8, 7},
			},
		}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		core := New()
		initB := core.Dispatch(&corev1.Event{
			NowMs: 50_010,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
				ClientInit: &corev1.ClientInitEvent{Platform: "web", Foreground: true, NetworkAvailable: true, DefaultServer: "https://ra.example.com"},
			}}},
		})
		stEff := findStorageEffect(initB, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
		resB := core.Dispatch(&corev1.Event{
			NowMs: 50_020,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{
					OpId: stEff.OpId,
					Entries: []*corev1.SecurityStorageEntry{{
						Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_OPERATION, Key: "pending", Revision: "1", Data: opBytes,
					}},
				},
			}}},
		})
		for _, eff := range resB.GetEffects() {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil {
				core.Dispatch(&corev1.Event{
					NowMs: 50_025,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
						RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: rpc.OpId, HttpStatus: 503, DiagnosticMessage: "offline"},
					}}},
				})
			}
		}
		s := core.m.ensureSec()
		s.ui.RecPhase = phase
		s.ui.RecNewCode = "NEW-CODE-9999"
		s.ui.RecCodeSaved = true
		s.ui.Status = pendingUnsaved
		return core
	}

	t.Run("complete_chains_after_confirm_and_blocks_duplicate_dispatch_while_busy", func(t *testing.T) {
		core := bootReadyRecovery(t, corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE)
		b1 := core.Dispatch(&corev1.Event{
			NowMs: 50_030,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingRecoveryAction{
				OnboardingRecoveryAction: &corev1.OnboardingRecoveryAction{Kind: corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE},
			}}},
		})
		w := findStorageEffect(b1, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS)
		if w == nil {
			t.Fatal("expected ConfirmRecoveryCodeSaved WRITE_CAS on single COMPLETE click")
		}
		if !core.m.ensureSec().ui.RecBusy {
			t.Fatal("expected RecBusy=true while confirm write is in flight")
		}

		// Duplicate dispatch while confirm write is in flight must be dropped by RecBusy.
		dup := core.Dispatch(&corev1.Event{
			NowMs: 50_035,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingRecoveryAction{
				OnboardingRecoveryAction: &corev1.OnboardingRecoveryAction{Kind: corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE},
			}}},
		})
		if findStorageEffect(dup, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS) != nil {
			t.Fatal("duplicate COMPLETE while RecBusy must not emit a second WRITE_CAS")
		}
		for _, eff := range dup.GetEffects() {
			if eff.GetTransport().GetRelayRpc() != nil {
				t.Fatal("duplicate COMPLETE while RecBusy must not emit a relay RPC")
			}
		}

		// Ack the confirm write -> chains exactly one COMPLETE_RECOVERY RPC.
		after := core.Dispatch(&corev1.Event{
			NowMs: 50_040,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: w.OpId, Revision: "2"},
			}}},
		})
		completeRPCs := 0
		for _, eff := range after.GetEffects() {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_COMPLETE_RECOVERY {
				completeRPCs++
			}
		}
		if completeRPCs != 1 {
			t.Fatalf("expected exactly 1 RELAY_RPC_METHOD_COMPLETE_RECOVERY after confirm ack, got %d", completeRPCs)
		}
	})

	t.Run("confirm_step_failure_stops_chain_without_running_next_op", func(t *testing.T) {
		core := bootReadyRecovery(t, corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE)
		b1 := core.Dispatch(&corev1.Event{
			NowMs: 50_100,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_OnboardingRecoveryAction{
				OnboardingRecoveryAction: &corev1.OnboardingRecoveryAction{Kind: corev1.OnboardingRecoveryActionKind_ONBOARDING_RECOVERY_ACTION_KIND_COMPLETE},
			}}},
		})
		w := findStorageEffect(b1, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS)
		if w == nil {
			t.Fatal("expected ConfirmRecoveryCodeSaved WRITE_CAS")
		}
		afterFail := core.Dispatch(&corev1.Event{
			NowMs: 50_110,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: w.OpId, Error: "disk full"},
			}}},
		})
		for _, eff := range afterFail.GetEffects() {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil {
				t.Fatalf("expected no chained RPC when confirm step fails, got method=%v", rpc.Method)
			}
		}
		rec := mustViewOnboarding(t, core).GetRecovery()
		if rec.Busy || !rec.GetBanner().GetVisible() {
			t.Fatalf("expected busy=false and error banner after confirm failure, got busy=%v banner=%+v", rec.Busy, rec.GetBanner())
		}
	})
}

func TestExitFailedCheckRetryReturnsToAwaitingConfirm(t *testing.T) {
	makeOrdinaryRecordBytes := func(t *testing.T) ([]byte, appTestActor) {
		t.Helper()
		auth := newAppTestActor(t, 0x81)
		ord := newAppTestActor(t, 0x82)
		recActor := newAppTestActor(t, 0x83)
		domain := devicesec.Digest("test-domain", auth.edP)
		epochSecret := bytes.Repeat([]byte{0x84}, 32)
		actors := map[string]appTestActor{auth.id: auth, ord.id: ord}
		s0, raw0 := buildAppPQGenesis(t, auth.id, domain, auth, recActor, epochSecret, 78_000)
		s1, raw1 := buildAppPQNextState(t, s0, auth, []devicesec.Member{auth.member(devicesec.Client), ord.member(devicesec.Client)}, nil, epochSecret, epochSecret, 79_000, actors)
		pin, err := s0.Pin()
		if err != nil {
			t.Fatal(err)
		}
		leaseRaw := buildAppPQLease(t, s1, auth, 79_000)
		ordBytes, err := (&security.PersistedRecord{
			Server:         "https://acct-ord.example.com",
			Pin:            pin,
			MemberID:       ord.id,
			Member:         true,
			States:         [][]byte{raw0, raw1},
			RecoveryProofs: [][]byte{nil, nil},
			Lease:          leaseRaw,
			DeviceMLKemPub: slices.Clone(ord.mlkemPub),
		}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		return ordBytes, ord
	}

	replyOrdinaryBootstrap := func(c *Core, nowMs int64, opID uint64, ordBytes []byte, ord appTestActor) *corev1.EffectBatch {
		return c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{
					OpId: opID, HasDeviceEd: true, DeviceEdPub: ord.edP, HasDeviceX: true, DeviceXPub: ord.xPub[:],
					HasDeviceMlkem: true, DeviceMlkemPub: ord.mlkemPub,
					Entries: []*corev1.SecurityStorageEntry{{
						Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "1", Data: ordBytes,
					}},
				},
			}}},
		})
	}

	cases := []struct {
		name           string
		intent         corev1.ExitIntentKind
		failPhase2     bool
		wantConfirmKey string
	}{
		{
			name:           "leave_request_phase_check_failed_retry_enters_awaiting_confirm",
			intent:         corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT,
			failPhase2:     false,
			wantConfirmKey: text.KeySecurityExit,
		},
		{
			name:           "leave_phase2_check_failed_retry_enters_awaiting_confirm",
			intent:         corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT,
			failPhase2:     true,
			wantConfirmKey: text.KeySecurityExit,
		},
		{
			name:           "rejoin_request_phase_check_failed_retry_enters_awaiting_confirm",
			intent:         corev1.ExitIntentKind_EXIT_INTENT_KIND_REJOIN_PAIRING,
			failPhase2:     false,
			wantConfirmKey: text.KeySecurityRejoin,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New()
			bootstrapCoreToReady(t, c, "https://acct-ord.example.com", "zh-CN", 80_000)
			c.clientCfg.exitPushUnregisterMode = corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_LOCAL_ONLY
			ordBytes, ord := makeOrdinaryRecordBytes(t)

			reqB := c.Dispatch(&corev1.Event{
				NowMs: 80_100,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{
					ExitRequest: &corev1.ExitRequestAction{Intent: tc.intent},
				}}},
			})
			st1 := findStorageEffect(reqB, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
			if st1 == nil {
				t.Fatal("expected initial READ_BOOTSTRAP")
			}

			if tc.failPhase2 {
				// Succeed phase 1 -> AWAITING_CONFIRM, then confirm -> fail phase-2 check -> FAILED.
				replyOrdinaryBootstrap(c, 80_110, st1.OpId, ordBytes, ord)
				if vm := mustViewExitConfirm(t, c); vm.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM {
					t.Fatalf("expected AWAITING_CONFIRM after phase-1 check, got %v", vm.Step)
				}
				conf1 := c.Dispatch(&corev1.Event{
					NowMs: 80_120,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{
						ExitConfirm: &corev1.ExitConfirmAction{Confirm: true},
					}}},
				})
				st2 := findStorageEffect(conf1, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
				c.Dispatch(&corev1.Event{
					NowMs: 80_130,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
						SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: st2.OpId, Error: "offline"},
					}}},
				})
			} else {
				// Fail phase 1 -> FAILED.
				c.Dispatch(&corev1.Event{
					NowMs: 80_110,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
						SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: st1.OpId, Error: "offline"},
					}}},
				})
			}

			failedVM := mustViewExitConfirm(t, c)
			if failedVM.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED || failedVM.GetConfirmLabel().GetKey() != text.KeyCommonRetry {
				t.Fatalf("expected FAILED with common.retry, got step=%v label=%+v", failedVM.Step, failedVM.GetConfirmLabel())
			}

			// Clicking Retry from FAILED must re-check and stop at AWAITING_CONFIRM — NEVER delete keys directly.
			retryB := c.Dispatch(&corev1.Event{
				NowMs: 80_200,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{
					ExitConfirm: &corev1.ExitConfirmAction{Confirm: true},
				}}},
			})
			stRetry := findStorageEffect(retryB, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
			if stRetry == nil {
				t.Fatal("expected READ_BOOTSTRAP on retry")
			}
			afterRetry := replyOrdinaryBootstrap(c, 80_210, stRetry.OpId, ordBytes, ord)
			if findUnregisterPushEffect(afterRetry) != nil || findStorageEffect(afterRetry, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) != nil {
				t.Fatal("retrying from FAILED check must NOT execute push unregister or CLEAR_ALL before user confirms warning")
			}
			awaitVM := mustViewExitConfirm(t, c)
			if awaitVM.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM {
				t.Fatalf("expected AWAITING_CONFIRM after retry check succeeds, got %v", awaitVM.Step)
			}
			if awaitVM.GetConfirmLabel().GetKey() != tc.wantConfirmKey {
				t.Fatalf("confirm_label = %+v, want %q", awaitVM.GetConfirmLabel(), tc.wantConfirmKey)
			}
			if awaitVM.GetWarningBody() == nil || awaitVM.GetWarningBody().GetKey() == "" {
				t.Fatalf("expected non-empty risk warning body in AWAITING_CONFIRM, got %+v", awaitVM.GetWarningBody())
			}

			// Second confirmation from AWAITING_CONFIRM (now with intent-named button) proceeds to execution.
			execReq := c.Dispatch(&corev1.Event{
				NowMs: 80_300,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{
					ExitConfirm: &corev1.ExitConfirmAction{Confirm: true},
				}}},
			})
			stExec := findStorageEffect(execReq, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP)
			execB := replyOrdinaryBootstrap(c, 80_310, stExec.OpId, ordBytes, ord)
			if findUnregisterPushEffect(execB) == nil {
				t.Fatal("expected UnregisterPushOnExitEffect after confirming from AWAITING_CONFIRM")
			}
		})
	}
}
