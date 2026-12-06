package app

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func mustViewClientDetail(t *testing.T, c *Core, deviceID string) *corev1.ClientDetailViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_ClientDetail{
		ClientDetail: &corev1.ClientDetailScreenRequest{DeviceId: deviceID},
	}})
	if err != nil {
		t.Fatalf("View(ClientDetail): %v", err)
	}
	return vm.GetClientDetail()
}

func mustViewDevices(t *testing.T, c *Core) *corev1.DevicesViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Devices{
		Devices: &corev1.DevicesScreenRequest{},
	}})
	if err != nil {
		t.Fatalf("View(Devices): %v", err)
	}
	return vm.GetDevices()
}

func mustViewMachineSettings(t *testing.T, c *Core, machineID string) *corev1.MachineSettingsViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineSettings{
		MachineSettings: &corev1.MachineSettingsScreenRequest{MachineId: machineID},
	}})
	if err != nil {
		t.Fatalf("View(MachineSettings): %v", err)
	}
	return vm.GetMachineSettings()
}

// p4aSecHarness is a deterministic in-memory shell driver for Core security/settings workflows
// (Ed25519 signing, X25519 ECDH, CAS storage, entropy, and scripted RelayRpc replies).
type p4aSecHarness struct {
	t            *testing.T
	core         *Core
	nowMs        int64
	server       string
	selfID       string
	machineID    string
	edPub        ed25519.PublicKey
	edPriv       ed25519.PrivateKey
	xPub         []byte
	xPriv        *ecdh.PrivateKey
	domain       [32]byte
	states       []*v1.SecurityState
	leaseRaw     []byte
	storage      map[string]*corev1.SecurityStorageEntry
	loginToken   string
	rpcHandler   func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent
	observedRPCs []corev1.RelayRpcMethod
}

func newP4ASecHarness(t *testing.T, withMachine bool) *p4aSecHarness {
	t.Helper()
	nowMs := int64(1_760_000_000_000)
	server := "https://ra.example.com"
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xPub := xPriv.PublicKey().Bytes()
	recEdPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	selfMember, err := devicesec.NewMember(edPub, xPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	domain := devicesec.Digest("p4a-test-domain", edPub)
	var epochSecret [32]byte
	if _, err := rand.Read(epochSecret[:]); err != nil {
		t.Fatal(err)
	}
	u0, err := devicesec.NewGenesis(selfMember.ID, domain, selfMember, [32]byte(recEdPub), epochSecret[:], uint64(nowMs-2_000), appTestHPKE{})
	if err != nil {
		t.Fatal(err)
	}
	sb0, err := u0.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	u0.Signature = ed25519.Sign(edPriv, sb0)
	s0Raw, err := u0.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	s0, err := devicesec.ParseState(s0Raw)
	if err != nil {
		t.Fatal(err)
	}
	states := []*v1.SecurityState{{State: s0Raw}}
	rawStates := [][]byte{s0Raw}
	proofs := [][]byte{nil}
	head := s0
	var machineID string
	if withMachine {
		mEdPub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		mXPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		mMember, err := devicesec.NewMember(mEdPub, mXPriv.PublicKey().Bytes(), devicesec.Machine)
		if err != nil {
			t.Fatal(err)
		}
		machineID = mMember.ID
		var epoch1 [32]byte
		if _, err := rand.Read(epoch1[:]); err != nil {
			t.Fatal(err)
		}
		u1, err := devicesec.NewMembershipState(head, []devicesec.Member{selfMember, mMember}, nil, epoch1[:], epoch1[:], uint64(nowMs-1_500), appTestHPKE{}, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		sb1, err := u1.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		u1.Signature = ed25519.Sign(edPriv, sb1)
		s1Raw, err := u1.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		s1, err := devicesec.ParseState(s1Raw)
		if err != nil {
			t.Fatal(err)
		}
		states = append(states, &v1.SecurityState{State: s1Raw})
		rawStates = append(rawStates, s1Raw)
		proofs = append(proofs, nil)
		head = s1
	}

	pin, err := s0.Pin()
	if err != nil {
		t.Fatal(err)
	}
	lease, err := devicesec.NewLease(head, uint64(nowMs-1_000))
	if err != nil {
		t.Fatal(err)
	}
	lb, err := lease.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	lease.Signature = ed25519.Sign(edPriv, lb)
	leaseRaw, err := lease.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}

	rec := &security.PersistedRecord{
		Server:         server,
		Pin:            pin,
		MemberID:       selfMember.ID,
		Member:         true,
		States:         rawStates,
		RecoveryProofs: proofs,
		Lease:          leaseRaw,
	}
	recBytes, err := rec.Encode()
	if err != nil {
		t.Fatal(err)
	}

	h := &p4aSecHarness{
		t:          t,
		core:       New(),
		nowMs:      nowMs,
		server:     server,
		selfID:     selfMember.ID,
		machineID:  machineID,
		edPub:      edPub,
		edPriv:     edPriv,
		xPub:       xPub,
		xPriv:      xPriv,
		domain:     domain,
		states:     states,
		leaseRaw:   leaseRaw,
		loginToken: "tok-initial",
		storage: map[string]*corev1.SecurityStorageEntry{
			storageMapKey(corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, "record"): {
				Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
				Key:      "record",
				Revision: "1",
				Data:     recBytes,
			},
		},
	}

	// Bootstrap Core via ClientInit.
	batch := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
			ClientInit: &corev1.ClientInitEvent{
				UiLocale:               "zh-CN",
				Platform:               "web",
				DeviceDescription:      "Chrome",
				InlineCrypto:           true,
				Foreground:             true,
				NetworkAvailable:       true,
				DefaultServer:          server,
				ExitPushUnregisterMode: corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_WEB_PUSH,
			},
		}}},
	})
	h.pump(batch)
	if got := mustViewAppRoot(t, h.core).Stage; got != corev1.AppRootStage_APP_ROOT_STAGE_READY {
		t.Fatalf("bootstrap stage = %v, want READY", got)
	}
	return h
}

func storageMapKey(bucket corev1.SecurityStoreBucket, key string) string {
	return bucket.String() + ":" + key
}

func (h *p4aSecHarness) dispatch(ev *corev1.Event) *corev1.EffectBatch {
	h.nowMs += 10
	if ev.NowMs == 0 {
		ev.NowMs = h.nowMs
	}
	if ev.MonoMs == 0 {
		ev.MonoMs = h.nowMs
	}
	return h.core.Dispatch(ev)
}

// pump drives all synchronous shell effects (storage, key sign/agree, entropy, and RPCs)
// until quiescent or until stopAt returns true for an emitted effect.
func (h *p4aSecHarness) pump(initial *corev1.EffectBatch) []*corev1.Effect {
	return h.pumpUntil(initial, nil)
}

func (h *p4aSecHarness) pumpUntil(initial *corev1.EffectBatch, stopAt func(*corev1.Effect) bool) []*corev1.Effect {
	h.t.Helper()
	var collected []*corev1.Effect
	queue := []*corev1.Effect{}
	if initial != nil {
		queue = append(queue, initial.Effects...)
	}
	for step := 0; step < 64 && len(queue) > 0; step++ {
		eff := queue[0]
		queue = queue[1:]
		collected = append(collected, eff)
		if stopAt != nil && stopAt(eff) {
			return collected
		}
		var reply *corev1.Event
		if req := eff.GetLifecycle().GetRequestEntropy(); req != nil {
			nBytes := max(int(req.MinRandomBytes), 64)
			buf := make([]byte, nBytes)
			if _, err := rand.Read(buf); err != nil {
				h.t.Fatal(err)
			}
			reply = &corev1.Event{
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
					EntropyProvided: &corev1.EntropyProvided{
						RandomIds:   []string{"id-1", "id-2", "id-3", "id-4"},
						UnitFloats:  []float64{0.1, 0.2, 0.3, 0.4},
						RandomBytes: buf,
					},
				}}},
			}
		} else if st := eff.GetSecurity().GetSecurityStorage(); st != nil {
			reply = &corev1.Event{
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
					SecurityStorageResult: h.execStorage(st),
				}}},
			}
		} else if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
			sig := ed25519.Sign(h.edPriv, ks.Message)
			reply = &corev1.Event{
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
					SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: ks.OpId, Signature: sig},
				}}},
			}
		} else if ka := eff.GetSecurity().GetSecurityKeyAgree(); ka != nil {
			peerPub, err := ecdh.X25519().NewPublicKey(ka.PeerPublic)
			if err != nil {
				h.t.Fatalf("peer pubkey: %v", err)
			}
			shared, err := h.xPriv.ECDH(peerPub)
			if err != nil {
				h.t.Fatalf("ecdh: %v", err)
			}
			reply = &corev1.Event{
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{
					SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: ka.OpId, Shared: shared},
				}}},
			}
		} else if ke := eff.GetSecurity().GetSecurityKeyEncapsulate(); ke != nil {
			pairs := make([]*corev1.SecurityEncapsulatedPair, 0, len(ke.Recipients))
			for _, rec := range ke.Recipients {
				ephem, err := ecdh.X25519().GenerateKey(rand.Reader)
				if err != nil {
					h.t.Fatal(err)
				}
				peerPub, err := ecdh.X25519().NewPublicKey(rec.XPublic)
				if err != nil {
					h.t.Fatal(err)
				}
				dh, err := ephem.ECDH(peerPub)
				if err != nil {
					h.t.Fatal(err)
				}
				pairs = append(pairs, &corev1.SecurityEncapsulatedPair{
					MemberId: rec.MemberId,
					Enc:      ephem.PublicKey().Bytes(),
					Dh:       dh,
				})
			}
			reply = &corev1.Event{
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyEncapsulated{
					SecurityKeyEncapsulated: &corev1.SecurityKeyEncapsulatedEvent{OpId: ke.OpId, Pairs: pairs},
				}}},
			}
		} else if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil {
			h.observedRPCs = append(h.observedRPCs, rpc.Method)
			var res *corev1.RelayRpcResultEvent
			if h.rpcHandler != nil {
				res = h.rpcHandler(rpc)
			}
			if res == nil {
				switch rpc.Method {
				case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
					var chal [32]byte
					copy(chal[:], "0123456789abcdef0123456789abcdef")
					res = okRPC(rpc.OpId, &v1.GetChallengeResponse{Challenge: chal[:]})
				case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN:
					res = okRPC(rpc.OpId, &v1.LoginResponse{
						Token:     "tok-fresh",
						ExpiresMs: h.nowMs + 7*24*3600_000,
					})
				}
			}
			if res != nil {
				reply = &corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
						RelayRpcResult: res,
					}}},
				}
			}
		}
		if reply != nil {
			next := h.dispatch(reply)
			if next != nil {
				queue = append(queue, next.Effects...)
			}
		}
	}
	return collected
}

func (h *p4aSecHarness) execStorage(st *corev1.SecurityStorageEffect) *corev1.SecurityStorageResultEvent {
	res := &corev1.SecurityStorageResultEvent{OpId: st.OpId}
	switch st.Op {
	case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP:
		res.HasDeviceEd = len(h.edPub) > 0
		res.DeviceEdPub = h.edPub
		res.HasDeviceX = len(h.xPub) > 0
		res.DeviceXPub = h.xPub
		res.LoginToken = h.loginToken
		res.LoginTokenExpiresMs = h.nowMs + 7*24*3600_000
		for _, entry := range h.storage {
			res.Entries = append(res.Entries, proto.CloneOf(entry))
		}
	case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ:
		if entry, ok := h.storage[storageMapKey(st.Bucket, st.Key)]; ok {
			res.Found = true
			res.Revision = entry.Revision
			res.Data = append([]byte(nil), entry.Data...)
		}
	case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS:
		k := storageMapKey(st.Bucket, st.Key)
		cur, exists := h.storage[k]
		if st.CreateOnly && exists {
			res.Conflict = true
			return res
		}
		if st.ExpectedRevision != "" && (!exists || cur.Revision != st.ExpectedRevision) {
			res.Conflict = true
			return res
		}
		h.storage[k] = &corev1.SecurityStorageEntry{
			Bucket: st.Bucket, Key: st.Key, Revision: st.NextRevision, Data: append([]byte(nil), st.Data...),
		}
		res.Found = true
		res.Revision = st.NextRevision
	case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_DELETE_CAS:
		k := storageMapKey(st.Bucket, st.Key)
		cur, exists := h.storage[k]
		if st.ExpectedRevision != "" && exists && cur.Revision != st.ExpectedRevision {
			res.Conflict = true
			return res
		}
		delete(h.storage, k)
	case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_BATCH_COMMIT:
		for _, w := range st.Batch {
			k := storageMapKey(w.Bucket, w.Key)
			if w.Remove {
				delete(h.storage, k)
			} else {
				h.storage[k] = &corev1.SecurityStorageEntry{
					Bucket: w.Bucket, Key: w.Key, Revision: w.NextRevision, Data: append([]byte(nil), w.Data...),
				}
			}
		}
	case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL:
		clear(h.storage)
		h.loginToken = ""
	}
	return res
}

func (h *p4aSecHarness) getStatesResp(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
	var req v1.GetSecurityStatesRequest
	_ = proto.Unmarshal(eff.RequestBytes, &req)
	var out []*v1.SecurityState
	var headEpoch uint64
	for _, s := range h.states {
		st, err := devicesec.ParseState(s.State)
		if err != nil {
			continue
		}
		if st.Core.Epoch > headEpoch {
			headEpoch = st.Core.Epoch
		}
		if st.Core.Epoch > req.AfterEpoch {
			out = append(out, s)
		}
	}
	return okRPC(eff.OpId, &v1.GetSecurityStatesResponse{
		States:    out,
		HeadEpoch: headEpoch,
		Lease:     h.leaseRaw,
	})
}

func okRPC(opID uint64, msg proto.Message) *corev1.RelayRpcResultEvent {
	raw, err := proto.Marshal(msg)
	if err != nil {
		panic(err)
	}
	return &corev1.RelayRpcResultEvent{OpId: opID, HttpStatus: 200, ResponseBytes: raw}
}

func TestUpdateClientNameInCore(t *testing.T) {
	t.Run("SuccessTrimsTruncatesAndRefreshes", func(t *testing.T) {
		h := newP4ASecHarness(t, true)
		var storedMeta *v1.Envelope
		var storedRev uint64
		var listCalls int
		var putCalls int
		var pendingPut *corev1.RelayRpcEffect

		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				listCalls++
				return okRPC(eff.OpId, &v1.ListDevicesResponse{
					Devices: []*v1.Device{{
						Id:           h.selfID,
						Kind:         v1.DeviceKind_DEVICE_KIND_CLIENT,
						Meta:         storedMeta,
						MetaRevision: storedRev,
					}},
				})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_DEVICE_META:
				putCalls++
				// Pause before replying so we can assert saving=true and dedup while in flight.
				pendingPut = eff
				return nil
			default:
				return nil
			}
		}

		longName := "  " + strings.Repeat("名", int(machine.MaxClientNameLength)+5) + "  "
		batch := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
				UpdateClientName: &corev1.UpdateClientNameEvent{
					DeviceId: h.selfID,
					Name:     longName,
				},
			}}},
		})
		h.pump(batch)
		if pendingPut == nil {
			t.Fatal("expected PUT_DEVICE_META RelayRpcEffect")
		}
		if vm := mustViewClientDetail(t, h.core, h.selfID); !vm.RenameSaving || !text.IsEmpty(vm.RenameError) {
			t.Fatalf("during save: saving=%v err=%+v, want saving=true err=nil", vm.RenameSaving, vm.RenameError)
		}
		if otherVM := mustViewClientDetail(t, h.core, h.machineID); otherVM.RenameSaving {
			t.Fatalf("saving state leaked to another device's ClientDetailViewModel")
		}

		// Duplicate submission while in flight must be ignored.
		dupBatch := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
				UpdateClientName: &corev1.UpdateClientNameEvent{
					DeviceId: h.selfID,
					Name:     "ignored-dup",
				},
			}}},
		})
		h.pump(dupBatch)
		if putCalls != 1 {
			t.Fatalf("duplicate submission started second PUT_DEVICE_META (putCalls=%d)", putCalls)
		}

		var putReq v1.PutDeviceMetaRequest
		if err := proto.Unmarshal(pendingPut.RequestBytes, &putReq); err != nil {
			t.Fatalf("unmarshal PutDeviceMetaRequest: %v", err)
		}
		storedMeta = putReq.Meta
		storedRev = putReq.ExpectedRevision + 1

		// Complete PUT_DEVICE_META; Core must clear RenameSaving and trigger ForceRefreshDevices.
		putRes := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: okRPC(pendingPut.OpId, &v1.PutDeviceMetaResponse{Applied: true}),
			}}},
		})
		h.pump(putRes)

		vm := mustViewClientDetail(t, h.core, h.selfID)
		if vm.RenameSaving || !text.IsEmpty(vm.RenameError) {
			t.Fatalf("after save: saving=%v err=%+v, want saving=false err=nil", vm.RenameSaving, vm.RenameError)
		}
		wantName := strings.Repeat("名", int(machine.MaxClientNameLength))
		if vm.CustomName != wantName || vm.DisplayName != wantName {
			t.Fatalf("updated name = (%q, %q), want %q (listCalls=%d)", vm.CustomName, vm.DisplayName, wantName, listCalls)
		}

		// RestoreDefault clears custom name to "".
		pendingPut = nil
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				return okRPC(eff.OpId, &v1.ListDevicesResponse{
					Devices: []*v1.Device{{
						Id:           h.selfID,
						Kind:         v1.DeviceKind_DEVICE_KIND_CLIENT,
						Meta:         storedMeta,
						MetaRevision: storedRev,
					}},
				})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_DEVICE_META:
				var req v1.PutDeviceMetaRequest
				if err := proto.Unmarshal(eff.RequestBytes, &req); err != nil {
					t.Fatal(err)
				}
				storedMeta = req.Meta
				storedRev = req.ExpectedRevision + 1
				return okRPC(eff.OpId, &v1.PutDeviceMetaResponse{Applied: true})
			default:
				return nil
			}
		}
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
				UpdateClientName: &corev1.UpdateClientNameEvent{
					DeviceId:       h.selfID,
					Name:           "ignored-when-restore-default",
					RestoreDefault: true,
				},
			}}},
		}))
		vm = mustViewClientDetail(t, h.core, h.selfID)
		if vm.CustomName != "" || vm.RenameSaving || !text.IsEmpty(vm.RenameError) {
			t.Fatalf("after restore default: customName=%q saving=%v err=%+v", vm.CustomName, vm.RenameSaving, vm.RenameError)
		}
	})

	t.Run("RejectsNonSelfDeviceAndSupportsClearError", func(t *testing.T) {
		h := newP4ASecHarness(t, true)
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
				UpdateClientName: &corev1.UpdateClientNameEvent{
					DeviceId: h.machineID,
					Name:     "other",
				},
			}}},
		}))
		vm := mustViewClientDetail(t, h.core, h.machineID)
		if vm.RenameSaving {
			t.Fatal("expected RenameSaving=false after non-self rejection")
		}
		if vm.RenameError.GetKey() != text.KeyErrorsNamesCanOnlyBeChangedOnThatDevice {
			t.Fatalf("RenameError = %+v, want %s", vm.RenameError, text.KeyErrorsNamesCanOnlyBeChangedOnThatDevice)
		}

		// ClearError resets RenameError without starting an RPC.
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
				UpdateClientName: &corev1.UpdateClientNameEvent{
					DeviceId:   h.machineID,
					ClearError: true,
				},
			}}},
		}))
		if vm := mustViewClientDetail(t, h.core, h.machineID); !text.IsEmpty(vm.RenameError) {
			t.Fatalf("expected RenameError cleared, got %+v", vm.RenameError)
		}
	})

	t.Run("SurfacesRelayFailureInViewModel", func(t *testing.T) {
		h := newP4ASecHarness(t, false)
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			return &corev1.RelayRpcResultEvent{
				OpId:               eff.OpId,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
			}
		}
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
				UpdateClientName: &corev1.UpdateClientNameEvent{
					DeviceId: h.selfID,
					Name:     "Desk",
				},
			}}},
		}))
		vm := mustViewClientDetail(t, h.core, h.selfID)
		if vm.RenameSaving || text.IsEmpty(vm.RenameError) {
			t.Fatalf("after RPC failure: saving=%v err=%+v, want saving=false + localized error", vm.RenameSaving, vm.RenameError)
		}
	})
}

func TestRemoveDeviceAndDeleteMachineRecordsActions(t *testing.T) {
	t.Run("RemoveDeviceSuccessAndDeleteMachineRecordsSuccess", func(t *testing.T) {
		h := newP4ASecHarness(t, true)
		var deleteRecordsRPCs int
		var putStateRPCs int

		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
				return h.getStatesResp(eff)
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE:
				putStateRPCs++
				var req v1.PutSecurityStateRequest
				if err := proto.Unmarshal(eff.RequestBytes, &req); err != nil {
					t.Fatal(err)
				}
				for _, s := range req.States {
					h.states = append(h.states, s)
				}
				if len(req.Lease) > 0 {
					h.leaseRaw = req.Lease
				}
				headBytes := h.states[len(h.states)-1].State
				headState, err := devicesec.ParseState(headBytes)
				if err != nil {
					t.Fatal(err)
				}
				return okRPC(eff.OpId, &v1.PutSecurityStateResponse{
					HeadEpoch: headState.Core.Epoch,
					Head:      headBytes,
				})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_MACHINE_RECORDS:
				deleteRecordsRPCs++
				var req v1.DeleteMachineRecordsRequest
				if err := proto.Unmarshal(eff.RequestBytes, &req); err != nil {
					t.Fatal(err)
				}
				if req.MachineId != h.machineID {
					t.Fatalf("DeleteMachineRecords machine_id = %q, want %q", req.MachineId, h.machineID)
				}
				return okRPC(eff.OpId, &v1.DeleteMachineRecordsResponse{})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				return okRPC(eff.OpId, &v1.ListDevicesResponse{
					Devices: []*v1.Device{{Id: h.selfID, Kind: v1.DeviceKind_DEVICE_KIND_CLIENT}},
				})
			default:
				return nil
			}
		}

		// Step 1: Cannot delete records while machine is still an active member.
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_DeleteMachineRecords{
				DeleteMachineRecords: &corev1.DeleteMachineRecordsAction{MachineId: h.machineID},
			}}},
		}))
		msVM := mustViewMachineSettings(t, h.core, h.machineID)
		if msVM.DeviceAction.GetStatus() != corev1.DeviceManagementActionStatus_DEVICE_MANAGEMENT_ACTION_STATUS_FAILED ||
			msVM.DeviceAction.GetKind() != corev1.DeviceManagementActionKind_DEVICE_MANAGEMENT_ACTION_KIND_DELETE_MACHINE_RECORDS ||
			text.IsEmpty(msVM.DeviceAction.GetErrorText()) {
			t.Fatalf("delete records on live machine = %+v, want FAILED with error", msVM.DeviceAction)
		}
		if deleteRecordsRPCs != 0 {
			t.Fatalf("expected 0 DELETE_MACHINE_RECORDS RPCs while live, got %d", deleteRecordsRPCs)
		}

		// Step 2: Remove the machine via RemoveDeviceAction.
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
				RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: h.machineID},
			}}},
		}))
		if putStateRPCs == 0 {
			t.Fatal("expected PUT_SECURITY_STATE RPC during RemoveDeviceAction")
		}
		msVM = mustViewMachineSettings(t, h.core, h.machineID)
		if msVM.DeviceAction.GetStatus() != corev1.DeviceManagementActionStatus_DEVICE_MANAGEMENT_ACTION_STATUS_SUCCEEDED ||
			msVM.DeviceAction.GetKind() != corev1.DeviceManagementActionKind_DEVICE_MANAGEMENT_ACTION_KIND_REMOVE_DEVICE {
			t.Fatalf("after removeDevice: DeviceAction = %+v, want SUCCEEDED REMOVE_DEVICE", msVM.DeviceAction)
		}
		if other := mustViewMachineSettings(t, h.core, "other-machine"); other.DeviceAction != nil {
			t.Fatalf("DeviceAction leaked to unrelated machine: %+v", other.DeviceAction)
		}
		if devVM := mustViewDevices(t, h.core); devVM.DeviceAction.GetDeviceId() != h.machineID {
			t.Fatalf("DevicesViewModel.DeviceAction = %+v, want device_id=%q", devVM.DeviceAction, h.machineID)
		}

		// Step 3: Now DeleteMachineRecordsAction succeeds on the archived machine.
		prevSeq := msVM.DeviceAction.GetSeq()
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_DeleteMachineRecords{
				DeleteMachineRecords: &corev1.DeleteMachineRecordsAction{MachineId: h.machineID},
			}}},
		}))
		if deleteRecordsRPCs != 1 {
			t.Fatalf("DELETE_MACHINE_RECORDS RPCs = %d, want 1", deleteRecordsRPCs)
		}
		msVM = mustViewMachineSettings(t, h.core, h.machineID)
		if msVM.DeviceAction.GetStatus() != corev1.DeviceManagementActionStatus_DEVICE_MANAGEMENT_ACTION_STATUS_SUCCEEDED ||
			msVM.DeviceAction.GetKind() != corev1.DeviceManagementActionKind_DEVICE_MANAGEMENT_ACTION_KIND_DELETE_MACHINE_RECORDS ||
			msVM.DeviceAction.GetSeq() <= prevSeq {
			t.Fatalf("after deleteMachineRecords: DeviceAction = %+v (prevSeq=%d)", msVM.DeviceAction, prevSeq)
		}

		// MachineSettingsOpenEvent clears non-busy DeviceAction.
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineSettingsOpen{
				MachineSettingsOpen: &corev1.MachineSettingsOpenEvent{MachineId: h.machineID},
			}}},
		})
		if vm := mustViewMachineSettings(t, h.core, h.machineID); vm.DeviceAction != nil {
			t.Fatalf("expected MachineSettingsOpen to clear non-busy DeviceAction, got %+v", vm.DeviceAction)
		}
	})

	t.Run("RejectsSelfRemovalAndClearsWithClearDeviceActionEvent", func(t *testing.T) {
		h := newP4ASecHarness(t, false)
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			if eff.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
				return h.getStatesResp(eff)
			}
			return nil
		}
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
				RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: h.selfID},
			}}},
		}))
		cdVM := mustViewClientDetail(t, h.core, h.selfID)
		if cdVM.DeviceAction.GetStatus() != corev1.DeviceManagementActionStatus_DEVICE_MANAGEMENT_ACTION_STATUS_FAILED ||
			cdVM.DeviceAction.GetErrorText().GetKey() != text.KeySecurityTheManagingClientCannotBeRemovedDirectlyTransferManagement {
			t.Fatalf("self removal DeviceAction = %+v, want FAILED with manager-cannot-be-removed key", cdVM.DeviceAction)
		}
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ClearDeviceAction{
				ClearDeviceAction: &corev1.ClearDeviceActionEvent{DeviceId: h.selfID},
			}}},
		})
		if vm := mustViewClientDetail(t, h.core, h.selfID); vm.DeviceAction != nil {
			t.Fatalf("expected ClearDeviceAction to clear DeviceAction, got %+v", vm.DeviceAction)
		}
	})

	t.Run("UpdatesViewModelsImmediatelyBeforePostActionRefreshCompletes", func(t *testing.T) {
		h := newP4ASecHarness(t, true)
		rawMach, err := proto.Marshal(&v1.Machine{Id: h.machineID, Online: true})
		if err != nil {
			t.Fatal(err)
		}
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheBootstrapLoaded{
				CacheBootstrapLoaded: &corev1.CacheBootstrapLoadedEvent{
					RawMachines: [][]byte{rawMach},
				},
			}}},
		})
		holdRefresh := false
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				if holdRefresh {
					return nil
				}
				return okRPC(eff.OpId, &v1.ListDevicesResponse{
					Devices: []*v1.Device{
						{Id: h.selfID, Kind: v1.DeviceKind_DEVICE_KIND_CLIENT},
						{Id: h.machineID, Kind: v1.DeviceKind_DEVICE_KIND_MACHINE},
					},
				})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
				return h.getStatesResp(eff)
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE:
				var req v1.PutSecurityStateRequest
				if err := proto.Unmarshal(eff.RequestBytes, &req); err != nil {
					t.Fatal(err)
				}
				for _, s := range req.States {
					h.states = append(h.states, s)
				}
				if len(req.Lease) > 0 {
					h.leaseRaw = req.Lease
				}
				headBytes := h.states[len(h.states)-1].State
				headState, err := devicesec.ParseState(headBytes)
				if err != nil {
					t.Fatal(err)
				}
				return okRPC(eff.OpId, &v1.PutSecurityStateResponse{HeadEpoch: headState.Core.Epoch, Head: headBytes})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_MACHINE_RECORDS:
				return okRPC(eff.OpId, &v1.DeleteMachineRecordsResponse{})
			default:
				return nil
			}
		}

		// Populate initial device directory.
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RefreshDevices{
				RefreshDevices: &corev1.RefreshDevicesAction{},
			}}},
		}))
		settingsBefore, err := h.core.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
		if err != nil {
			t.Fatal(err)
		}
		if len(settingsBefore.GetSettings().Machines) != 1 || !settingsBefore.GetSettings().Machines[0].InDeviceDirectory {
			t.Fatalf("expected initial machine in device directory, got %+v", settingsBefore.GetSettings().Machines)
		}

		// Hold post-action LIST_DEVICES refresh so we observe the exact state when SUCCEEDED fires.
		holdRefresh = true
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
				RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: h.machineID},
			}}},
		}))
		msAfterRemove := mustViewMachineSettings(t, h.core, h.machineID)
		if msAfterRemove.DeviceAction.GetStatus() != corev1.DeviceManagementActionStatus_DEVICE_MANAGEMENT_ACTION_STATUS_SUCCEEDED {
			t.Fatalf("expected SUCCEEDED, got %+v", msAfterRemove.DeviceAction)
		}
		settingsAfterRemove, err := h.core.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
		if err != nil {
			t.Fatal(err)
		}
		if len(settingsAfterRemove.GetSettings().Machines) != 1 ||
			settingsAfterRemove.GetSettings().Machines[0].InDeviceDirectory ||
			settingsAfterRemove.GetSettings().Machines[0].Member {
			t.Fatalf("removed machine must be marked non-member & out of directory before refresh returns, got %+v", settingsAfterRemove.GetSettings().Machines)
		}

		// Delete machine records while refresh is still held: machine must vanish immediately.
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_DeleteMachineRecords{
				DeleteMachineRecords: &corev1.DeleteMachineRecordsAction{MachineId: h.machineID},
			}}},
		}))
		if msAfterDel := mustViewMachineSettings(t, h.core, h.machineID); msAfterDel.Found {
			t.Fatalf("deleted machine must disappear from MachineSettingsViewModel before refresh returns")
		}
		if devAfterDel := mustViewDevices(t, h.core); len(devAfterDel.Computers) != 0 {
			t.Fatalf("deleted machine must disappear from DevicesViewModel.Computers before refresh returns, got %+v", devAfterDel.Computers)
		}
	})
}

func TestDeleteAccountAction(t *testing.T) {
	t.Run("FailureSurfacesErrorAndCanBeCleared", func(t *testing.T) {
		h := newP4ASecHarness(t, false)
		if as := mustViewAccountSecurity(t, h.core); !as.CanDeleteAccount {
			t.Fatalf("expected CanDeleteAccount=true for authority")
		}
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
				return h.getStatesResp(eff)
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
				return &corev1.RelayRpcResultEvent{
					OpId:               eff.OpId,
					TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
				}
			default:
				return nil
			}
		}
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_DeleteAccount{
				DeleteAccount: &corev1.DeleteAccountAction{},
			}}},
		}))
		as := mustViewAccountSecurity(t, h.core)
		if as.DeleteAccountBusy || text.IsEmpty(as.DeleteAccountError) {
			t.Fatalf("after failed deleteAccount: busy=%v err=%+v", as.DeleteAccountBusy, as.DeleteAccountError)
		}
		if mustViewAppRoot(t, h.core).Stage != corev1.AppRootStage_APP_ROOT_STAGE_READY {
			t.Fatal("failed DeleteAccountAction must keep AppRootStage READY")
		}
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_DeleteAccount{
				DeleteAccount: &corev1.DeleteAccountAction{ClearError: true},
			}}},
		})
		if as := mustViewAccountSecurity(t, h.core); !text.IsEmpty(as.DeleteAccountError) {
			t.Fatalf("expected DeleteAccountError cleared, got %+v", as.DeleteAccountError)
		}
	})

	t.Run("SuccessDeletesOnRelayUnregistersPushClearsCachesAndResetsToOnboarding", func(t *testing.T) {
		h := newP4ASecHarness(t, false)
		var deleteAccountRPCs int
		var challenge [32]byte
		copy(challenge[:], "0123456789abcdef0123456789abcdef")

		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
				return h.getStatesResp(eff)
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
				return okRPC(eff.OpId, &v1.GetChallengeResponse{Challenge: challenge[:]})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT:
				deleteAccountRPCs++
				var req v1.DeleteAccountRequest
				if err := proto.Unmarshal(eff.RequestBytes, &req); err != nil {
					t.Fatal(err)
				}
				if len(req.Signature) != ed25519.SignatureSize {
					t.Fatalf("invalid signature length %d", len(req.Signature))
				}
				return okRPC(eff.OpId, &v1.DeleteAccountResponse{})
			default:
				return nil
			}
		}

		effs := h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_DeleteAccount{
				DeleteAccount: &corev1.DeleteAccountAction{},
			}}},
		}))
		if deleteAccountRPCs != 1 {
			t.Fatalf("DELETE_ACCOUNT RPCs = %d, want 1", deleteAccountRPCs)
		}
		// Must emit local push unregister (and NOT call SetPushSubscription on the deleted account).
		for _, m := range h.observedRPCs {
			if m == corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_SUBSCRIPTION || m == corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_TARGET {
				t.Fatalf("DeleteAccount must not issue relay push unregister RPC %v after account deletion", m)
			}
		}
		var unreg *corev1.UnregisterPushOnExitEffect
		var clearCaches *corev1.ClearAccountCachesEffect
		for _, eff := range effs {
			if u := eff.GetSecurity().GetUnregisterPushOnExit(); u != nil {
				unreg = u
			}
			if cc := eff.GetSecurity().GetClearAccountCaches(); cc != nil {
				clearCaches = cc
			}
		}
		if unreg == nil {
			t.Fatal("expected UnregisterPushOnExitEffect after DeleteAccount succeeds")
		}
		// C-2①: ClearAccountCachesEffect must be emitted immediately alongside UnregisterPushOnExitEffect
		// without waiting up to 3s for push unregistration.
		if clearCaches == nil || clearCaches.PreserveServer != h.server {
			t.Fatalf("C-2①: expected immediate ClearAccountCachesEffect alongside UnregisterPushOnExitEffect, got %+v (want preserve_server=%q)", clearCaches, h.server)
		}

		// Reply PushUnregistered first -> waits for AccountCachesCleared before resetting, no second CLEAR_ALL or ClearAccountCaches.
		afterPush := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{
				PushUnregistered: &corev1.PushUnregisteredEvent{OpId: unreg.OpId},
			}}},
		})
		if findStorageEffect(afterPush, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL) != nil {
			t.Fatal("DeleteAccount cleanup must not issue a redundant second CLEAR_ALL storage effect")
		}
		if findClearCachesEffect(afterPush) != nil {
			t.Fatal("DeleteAccount cleanup must not emit a duplicate ClearAccountCachesEffect")
		}
		if findRuntimeChangedEffect(afterPush) != nil {
			t.Fatal("DeleteAccount must wait for AccountCachesCleared before in-place reset")
		}

		// Reply AccountCachesCleared -> Core executes in-place exit reset to ONBOARDING.
		afterClear := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountCachesCleared{
				AccountCachesCleared: &corev1.AccountCachesClearedEvent{OpId: clearCaches.OpId},
			}}},
		})
		rc := findRuntimeChangedEffect(afterClear)
		if rc == nil || rc.Active {
			t.Fatalf("AccountRuntimeChangedEffect = %+v, want active=false", rc)
		}
		if stage := mustViewAppRoot(t, h.core).Stage; stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING {
			t.Fatalf("AppRootStage = %v, want ONBOARDING", stage)
		}
		if as := mustViewAccountSecurity(t, h.core); as.DeleteAccountBusy {
			t.Fatal("DeleteAccountBusy must be false after in-place exit reset")
		}
	})

	t.Run("CachesClearedBeforePushTimeoutResetsOnTimeout", func(t *testing.T) {
		h := newP4ASecHarness(t, false)
		var challenge [32]byte
		copy(challenge[:], "0123456789abcdef0123456789abcdef")
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
				return h.getStatesResp(eff)
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
				return okRPC(eff.OpId, &v1.GetChallengeResponse{Challenge: challenge[:]})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT:
				return okRPC(eff.OpId, &v1.DeleteAccountResponse{})
			default:
				return nil
			}
		}
		effs := h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_DeleteAccount{
				DeleteAccount: &corev1.DeleteAccountAction{},
			}}},
		}))
		var clearCaches *corev1.ClearAccountCachesEffect
		var pushTimer *corev1.ScheduleTimerEffect
		for _, eff := range effs {
			if cc := eff.GetSecurity().GetClearAccountCaches(); cc != nil {
				clearCaches = cc
			}
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Key == exitPushUnregisterTimerKey {
				pushTimer = st
			}
		}
		if clearCaches == nil || pushTimer == nil {
			t.Fatalf("expected parallel ClearAccountCachesEffect and push timeout timer, got clear=%+v timer=%+v", clearCaches, pushTimer)
		}
		// Caches finish first -> must wait for push unregister / timeout before resetting.
		afterClear := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountCachesCleared{
				AccountCachesCleared: &corev1.AccountCachesClearedEvent{OpId: clearCaches.OpId},
			}}},
		})
		if findRuntimeChangedEffect(afterClear) != nil {
			t.Fatal("must not reset before push unregistration settles or times out")
		}
		// Push timeout fires -> now both settled, must reset in place to ONBOARDING.
		afterTimeout := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{TimerId: pushTimer.TimerId, Kind: pushTimer.Kind, Key: pushTimer.Key},
			}}},
		})
		if rc := findRuntimeChangedEffect(afterTimeout); rc == nil || rc.Active {
			t.Fatalf("expected AccountRuntimeChangedEffect{active:false} after timeout, got %+v", rc)
		}
		if stage := mustViewAppRoot(t, h.core).Stage; stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING {
			t.Fatalf("AppRootStage = %v, want ONBOARDING", stage)
		}
	})

	t.Run("ConcurrentExitDuringDeleteAccountDoesNotBreakReset", func(t *testing.T) {
		h := newP4ASecHarness(t, false)
		var challenge [32]byte
		copy(challenge[:], "0123456789abcdef0123456789abcdef")
		var pendingDelete *corev1.RelayRpcEffect

		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
				return h.getStatesResp(eff)
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
				return okRPC(eff.OpId, &v1.GetChallengeResponse{Challenge: challenge[:]})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT:
				// Hold DELETE_ACCOUNT RPC in flight so ExitRequest arrives concurrently.
				pendingDelete = eff
				return nil
			default:
				return nil
			}
		}

		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_DeleteAccount{
				DeleteAccount: &corev1.DeleteAccountAction{},
			}}},
		}))
		if pendingDelete == nil {
			t.Fatal("expected in-flight DELETE_ACCOUNT RPC")
		}
		if as := mustViewAccountSecurity(t, h.core); !as.DeleteAccountBusy {
			t.Fatal("expected DeleteAccountBusy=true while DELETE_ACCOUNT is in flight")
		}

		// User triggers ExitRequest (and ExitConfirm) while DeleteAccount is in flight: must be rejected.
		exitBatch := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitRequest{
				ExitRequest: &corev1.ExitRequestAction{Intent: corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT},
			}}},
		})
		h.pump(exitBatch)
		if ec := mustViewExitConfirm(t, h.core); ec.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED {
			t.Fatalf("ExitRequest during DeleteAccount must be ignored; got ExitConfirmStep=%v", ec.Step)
		}

		// Now DELETE_ACCOUNT succeeds on the server; local security is wiped and cleanup MUST reach ONBOARDING.
		afterDelete := h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: okRPC(pendingDelete.OpId, &v1.DeleteAccountResponse{}),
			}}},
		}))
		var unreg *corev1.UnregisterPushOnExitEffect
		var clearCaches *corev1.ClearAccountCachesEffect
		for _, eff := range afterDelete {
			if u := eff.GetSecurity().GetUnregisterPushOnExit(); u != nil {
				unreg = u
			}
			if cc := eff.GetSecurity().GetClearAccountCaches(); cc != nil {
				clearCaches = cc
			}
		}
		if unreg == nil {
			t.Fatal("expected UnregisterPushOnExitEffect after DELETE_ACCOUNT completes")
		}
		if clearCaches == nil {
			t.Fatal("expected ClearAccountCachesEffect immediately after DELETE_ACCOUNT completes")
		}
		// A-2: During post-delete cleanup (SkipClearSecurity=true, Exit.Step=EXECUTING),
		// BuildExitConfirm MUST return CLOSED so iOS does not pop ExitConfirmOverlay.
		if ec := mustViewExitConfirm(t, h.core); ec.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED {
			t.Fatalf("A-2: BuildExitConfirm during DeleteAccount cleanup = %v, want CLOSED", ec.Step)
		}

		// Even if an ExitConfirm(false) arrives during post-delete cleanup, it must not abort reset.
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExitConfirm{
				ExitConfirm: &corev1.ExitConfirmAction{Confirm: false},
			}}},
		})

		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{
				PushUnregistered: &corev1.PushUnregisteredEvent{OpId: unreg.OpId},
			}}},
		})

		// Even if local cache deletion reports an error after server deletion, Core MUST still reset.
		afterClear := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountCachesCleared{
				AccountCachesCleared: &corev1.AccountCachesClearedEvent{OpId: clearCaches.OpId, Error: "disk error"},
			}}},
		})
		if rc := findRuntimeChangedEffect(afterClear); rc == nil || rc.Active {
			t.Fatalf("expected AccountRuntimeChangedEffect{active: false}, got %+v", rc)
		}
		if stage := mustViewAppRoot(t, h.core).Stage; stage != corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING {
			t.Fatalf("AppRootStage = %v, want ONBOARDING", stage)
		}
		if as := mustViewAccountSecurity(t, h.core); as.DeleteAccountBusy {
			t.Fatal("DeleteAccountBusy must be false after reset")
		}
	})
}

func TestP4ADemoModeActions(t *testing.T) {
	c := New()
	metaSelf, _ := proto.Marshal(&v1.DeviceMeta{Name: "Before", Platform: "web"})
	metaMini, _ := proto.Marshal(&v1.MachineMeta{Hostname: "Mini"})
	c.Dispatch(&corev1.Event{
		NowMs: 10_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "me",
					AuthorityDeviceId: "me",
					TrustedClientIds:  []string{"me", "peer"},
					TrustedMachineIds: []string{"mini"},
				},
				Devices: []*corev1.DemoDevice{
					{DeviceId: "me", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, RawMeta: metaSelf},
					{DeviceId: "peer", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT},
					{DeviceId: "mini", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE},
				},
				Machines: []*corev1.DemoMachine{
					{MachineId: "mini", Online: true, RawMeta: metaMini},
				},
			},
		}}},
	})

	if as := mustViewAccountSecurity(t, c); as.CanDeleteAccount {
		t.Fatal("expected CanDeleteAccount=false in demo mode")
	}

	// Rename self succeeds in demo mode and increments RenameSuccessSeq; rename non-self fails.
	c.Dispatch(&corev1.Event{
		NowMs: 10_010,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
			UpdateClientName: &corev1.UpdateClientNameEvent{DeviceId: "me", Name: "After"},
		}}},
	})
	if vm := mustViewClientDetail(t, c, "me"); vm.CustomName != "After" || vm.DisplayName != "After" || vm.RenameSuccessSeq != 1 {
		t.Fatalf("demo rename self = (%q, %q, seq=%d), want (After, After, seq=1)", vm.CustomName, vm.DisplayName, vm.RenameSuccessSeq)
	}
	c.Dispatch(&corev1.Event{
		NowMs: 10_020,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
			UpdateClientName: &corev1.UpdateClientNameEvent{DeviceId: "peer", Name: "Nope"},
		}}},
	})
	if vm := mustViewClientDetail(t, c, "peer"); vm.RenameError.GetKey() != text.KeyErrorsNamesCanOnlyBeChangedOnThatDevice || vm.RenameSuccessSeq != 0 {
		t.Fatalf("demo rename non-self = (err=%+v, seq=%d)", vm.RenameError, vm.RenameSuccessSeq)
	}

	// Remove peer client and machine; then delete machine records.
	c.Dispatch(&corev1.Event{
		NowMs: 10_025,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
			RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: "peer"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 10_030,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
			RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: "mini"},
		}}},
	})
	if vm := mustViewMachineSettings(t, c, "mini"); vm.DeviceAction.GetStatus() != corev1.DeviceManagementActionStatus_DEVICE_MANAGEMENT_ACTION_STATUS_SUCCEEDED || vm.Member {
		t.Fatalf("after demo remove mini: member=%v action=%+v", vm.Member, vm.DeviceAction)
	}
	c.Dispatch(&corev1.Event{
		NowMs: 10_040,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_DeleteMachineRecords{
			DeleteMachineRecords: &corev1.DeleteMachineRecordsAction{MachineId: "mini"},
		}}},
	})
	if vm := mustViewMachineSettings(t, c, "mini"); vm.Found || vm.DeviceAction.GetStatus() != corev1.DeviceManagementActionStatus_DEVICE_MANAGEMENT_ACTION_STATUS_SUCCEEDED {
		t.Fatalf("after demo delete records mini: found=%v action=%+v", vm.Found, vm.DeviceAction)
	}

	// Subsequent SeedDemoWorld re-sync with stale fixture data (simulating DemoRemote.syncDemoToCore / loadDevices)
	// MUST preserve Core's demo rename, client removal, and machine record deletion.
	c.Dispatch(&corev1.Event{
		NowMs: 10_050,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				ReplaceMachines: true,
				ReplaceDevices:  true,
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "me",
					AuthorityDeviceId: "me",
					TrustedClientIds:  []string{"me", "peer"},
					TrustedMachineIds: []string{"mini"},
					ArchiveMachineIds: []string{"mini"},
				},
				Devices: []*corev1.DemoDevice{
					{DeviceId: "me", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, RawMeta: metaSelf},
					{DeviceId: "peer", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT},
					{DeviceId: "mini", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE},
				},
				Machines: []*corev1.DemoMachine{
					{MachineId: "mini", Online: true, RawMeta: metaMini},
				},
			},
		}}},
	})
	if vm := mustViewClientDetail(t, c, "me"); vm.CustomName != "After" || vm.DisplayName != "After" {
		t.Fatalf("stale SeedDemoWorld reverted demo rename: got (%q, %q), want After", vm.CustomName, vm.DisplayName)
	}
	if vm := mustViewDevices(t, c); len(vm.Clients) != 1 || vm.Clients[0].DeviceId != "me" {
		t.Fatalf("stale SeedDemoWorld resurrected removed demo client: %+v", vm.Clients)
	}
	if vm := mustViewMachineSettings(t, c, "mini"); vm.Found {
		t.Fatalf("stale SeedDemoWorld resurrected deleted demo machine records")
	}
}

func TestP4AMutualExclusionClearSecurityAndEmptyRenameID(t *testing.T) {
	t.Run("EmptyDeviceIDDefaultsToSelfInNonDemoRename", func(t *testing.T) {
		h := newP4ASecHarness(t, true)
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				return okRPC(eff.OpId, &v1.ListDevicesResponse{
					Devices: []*v1.Device{{Id: h.selfID, Kind: v1.DeviceKind_DEVICE_KIND_CLIENT}},
				})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_DEVICE_META:
				return okRPC(eff.OpId, &v1.PutDeviceMetaResponse{Applied: true})
			default:
				return nil
			}
		}
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
				UpdateClientName: &corev1.UpdateClientNameEvent{DeviceId: "", Name: "EmptyIDPhone"},
			}}},
		}))
		vm := mustViewClientDetail(t, h.core, h.selfID)
		if vm.RenameSuccessSeq != 1 || vm.RenameError != nil {
			t.Fatalf("A-3①: empty DeviceId non-demo rename = (seq=%d, err=%+v), want seq=1 err=nil", vm.RenameSuccessSeq, vm.RenameError)
		}
	})

	t.Run("DeleteAccountMutualExclusionWithDeviceAndSecurityActions", func(t *testing.T) {
		h := newP4ASecHarness(t, true)
		var challenge [32]byte
		copy(challenge[:], "0123456789abcdef0123456789abcdef")
		var pendingDelete *corev1.RelayRpcEffect
		var putStateRPCs, listDevicesRPCs int

		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
				return h.getStatesResp(eff)
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
				return okRPC(eff.OpId, &v1.GetChallengeResponse{Challenge: challenge[:]})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT:
				pendingDelete = eff
				return nil
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE:
				putStateRPCs++
				return nil
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				listDevicesRPCs++
				return nil
			default:
				return nil
			}
		}

		// Start DeleteAccount and hold DELETE_ACCOUNT RPC in flight.
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_DeleteAccount{
				DeleteAccount: &corev1.DeleteAccountAction{},
			}}},
		}))
		if pendingDelete == nil {
			t.Fatal("expected in-flight DELETE_ACCOUNT RPC")
		}

		// While DeleteAccount is busy, RemoveDevice, DeleteMachineRecords, UpdateClientName,
		// AccountSecurityAction, and HandoffAction must all be rejected without queueing.
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
				RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: h.machineID},
			}}},
		})
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_DeleteMachineRecords{
				DeleteMachineRecords: &corev1.DeleteMachineRecordsAction{MachineId: h.machineID},
			}}},
		})
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateClientName{
				UpdateClientName: &corev1.UpdateClientNameEvent{DeviceId: h.selfID, Name: "Blocked"},
			}}},
		})
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountSecurityAction{
				AccountSecurityAction: &corev1.AccountSecurityAction{Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_RENEW_LEASE},
			}}},
		})
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_HandoffAction{
				HandoffAction: &corev1.HandoffAction{Kind: corev1.HandoffActionKind_HANDOFF_ACTION_KIND_OPEN},
			}}},
		})
		if listDevicesRPCs != 0 {
			t.Fatalf("A-1: expected 0 LIST_DEVICES RPCs while DeleteAccount busy, got %d", listDevicesRPCs)
		}

		// Even direct WorkflowUpdateDeviceMeta on security.Engine during DeleteAccount must fail stale without issuing RPC.
		metaEffs := h.core.m.sync.SecurityEngine().RunWorkflow(h.nowMs, security.WorkflowRequest{
			ID: 77_001, Kind: security.WorkflowUpdateDeviceMeta, DeviceID: h.selfID, Name: "DirectBlocked",
		}, nil)
		for _, eff := range metaEffs {
			if eff.GetTransport().GetRelayRpc() != nil {
				t.Fatalf("A-1: direct WorkflowUpdateDeviceMeta during DeleteAccount must not emit RPC, got %+v", eff)
			}
		}

		// Complete DELETE_ACCOUNT: no queued RemoveDevice or RenewLease may pump afterward.
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: okRPC(pendingDelete.OpId, &v1.DeleteAccountResponse{}),
			}}},
		}))
		if putStateRPCs != 0 {
			t.Fatalf("A-1: expected 0 PUT_SECURITY_STATE RPCs pumped after DeleteAccount, got %d", putStateRPCs)
		}
	})

	t.Run("DeleteAccountRejectedWhileRemoveDeviceBusy", func(t *testing.T) {
		h := newP4ASecHarness(t, true)
		var heldStates *corev1.RelayRpcEffect
		var deleteRPCs int
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
				heldStates = eff
				return nil
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT:
				deleteRPCs++
				return nil
			default:
				return nil
			}
		}
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
				RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: h.machineID},
			}}},
		}))
		if heldStates == nil {
			t.Fatal("expected RemoveDevice to hold GET_SECURITY_STATES in flight")
		}
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_DeleteAccount{
				DeleteAccount: &corev1.DeleteAccountAction{},
			}}},
		})
		if as := mustViewAccountSecurity(t, h.core); as.DeleteAccountBusy {
			t.Fatal("A-1: DeleteAccount must be rejected while RemoveDevice is busy")
		}
		if deleteRPCs != 0 {
			t.Fatalf("expected 0 DELETE_ACCOUNT RPCs, got %d", deleteRPCs)
		}
	})

	t.Run("ClearSecurityCancelsInFlightRemoveDeviceWithoutPostClearWriteCAS", func(t *testing.T) {
		h := newP4ASecHarness(t, true)
		var heldRemoveRPC *corev1.RelayRpcEffect
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			if eff.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES && heldRemoveRPC == nil {
				heldRemoveRPC = eff
				return nil
			}
			return nil
		}
		// Start RemoveDevice; hold its GET_SECURITY_STATES RPC in flight.
		h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
				RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: h.machineID},
			}}},
		}))
		if heldRemoveRPC == nil {
			t.Fatal("expected in-flight GET_SECURITY_STATES from RemoveDevice")
		}
		// Trigger ClearSecurity directly while RemoveDevice is in flight.
		clearEffs := h.core.m.sync.SecurityEngine().RunWorkflow(h.nowMs, security.WorkflowRequest{
			ID: 88_001, Kind: security.WorkflowClearSecurity,
		}, nil)
		var clearStorage *corev1.SecurityStorageEffect
		for _, eff := range clearEffs {
			if st := eff.GetSecurity().GetSecurityStorage(); st != nil && st.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL {
				clearStorage = st
			}
		}
		if clearStorage == nil {
			t.Fatal("expected CLEAR_ALL storage effect")
		}
		// Complete CLEAR_ALL, then deliver the stale GET_SECURITY_STATES reply for the cancelled RemoveDevice.
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: clearStorage.OpId},
			}}},
		})
		staleBatch := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: h.getStatesResp(heldRemoveRPC),
			}}},
		})
		if findStorageEffect(staleBatch, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS) != nil {
			t.Fatal("A-1: stale in-flight RemoveDevice must not emit WRITE_CAS after ClearSecurity")
		}
	})

	t.Run("DeleteAccountStopsSyncAndSuppressesAllCacheWritesBeforeReset", func(t *testing.T) {
		h := newP4ASecHarness(t, true)
		var challenge [32]byte
		copy(challenge[:], "0123456789abcdef0123456789abcdef")
		h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
			switch eff.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
				return h.getStatesResp(eff)
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
				return okRPC(eff.OpId, &v1.GetChallengeResponse{Challenge: challenge[:]})
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT:
				return okRPC(eff.OpId, &v1.DeleteAccountResponse{})
			default:
				return nil
			}
		}

		// Start sync and arm active schedule/visible/machine-poll state so DeleteAccount has
		// live sync activity to shut down before emitting ClearAccountCaches.
		startBatch := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{
					Kind:         corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START,
					ScopeHmacKey: bytes.Repeat([]byte{0x5a}, 32),
				},
			}}},
		})
		startEffs := h.pump(startBatch)
		legID := testrelay.FindOpenStreamLeg(startEffs)
		if legID != 0 {
			h.dispatch(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
					StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: h.nowMs},
				}}},
			})
		}

		// Trigger DeleteAccount -> succeeds on relay, clears security, stops sync, and emits ClearAccountCaches + UnregisterPush.
		effs := h.pump(h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_DeleteAccount{
				DeleteAccount: &corev1.DeleteAccountAction{},
			}}},
		}))
		var clearCaches *corev1.ClearAccountCachesEffect
		var unreg *corev1.UnregisterPushOnExitEffect
		var closeStreamIdx, clearCachesIdx = -1, -1
		for i, eff := range effs {
			if eff.GetTransport().GetCloseStream() != nil && closeStreamIdx < 0 {
				closeStreamIdx = i
			}
			if cc := eff.GetSecurity().GetClearAccountCaches(); cc != nil {
				clearCaches = cc
				clearCachesIdx = i
			}
			if u := eff.GetSecurity().GetUnregisterPushOnExit(); u != nil {
				unreg = u
			}
			if isAccountCacheWriteEffect(eff) {
				t.Fatalf("DeleteAccount teardown emitted cache-write effect: %+v", eff)
			}
		}
		if clearCaches == nil || unreg == nil {
			t.Fatalf("expected both ClearAccountCaches and UnregisterPushOnExit, got clear=%+v unreg=%+v", clearCaches, unreg)
		}
		if legID != 0 && (closeStreamIdx < 0 || closeStreamIdx > clearCachesIdx) {
			t.Fatalf("expected CloseStream (idx=%d) before ClearAccountCaches (idx=%d)", closeStreamIdx, clearCachesIdx)
		}
		if !h.core.m.sync.IsStopped() || !h.core.m.sync.IsExitingAccount() {
			t.Fatalf("expected sync stopped and exitingAccount=true immediately after DeleteAccount, stopped=%v exiting=%v",
				h.core.m.sync.IsStopped(), h.core.m.sync.IsExitingAccount())
		}

		// During the push-unregister window (after ClearAccountCaches, before executeInPlaceExitReset),
		// late UI/storage events must emit ZERO account cache-write effects.
		assertNoCacheWrites := func(label string, b *corev1.EffectBatch) {
			t.Helper()
			for _, eff := range b.GetEffects() {
				if isAccountCacheWriteEffect(eff) {
					t.Fatalf("%s emitted cache-write effect during DeleteAccount teardown window: %+v", label, eff)
				}
			}
		}
		assertNoCacheWrites("HomeSetScope", h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeSetScope{
				HomeSetScope: &corev1.HomeSetScopeAction{ScopeKey: "/repo"},
			}}},
		}))
		assertNoCacheWrites("SetNotificationPref", h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyAttention: proto.Bool(true)},
			}}},
		}))
		ss := ensureSchedState(h.core.m.state)
		snap := ensureSchedMachine(ss, h.machineID)
		snap.Tasks = []*schedule.Task{{
			ID: "t-del", Runs: []schedule.Run{{ID: "r-del", SessionID: "s-del", Notified: true}},
		}}
		ss.Seen.LoadSeen(h.machineID, nil, true)
		ss.Seen.Observe(h.machineID, snap.Tasks, true)
		assertNoCacheWrites("SetVisibleSession", h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
				SetVisibleSession: &corev1.SetVisibleSessionAction{OwnerId: "o-del", SessionId: "s-del"},
			}}},
		}))
		assertNoCacheWrites("DraftSetOriginal", h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetOriginal{
				DraftSetOriginal: &corev1.DraftSetOriginalAction{
					Scope:    &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: "/repo"},
					Original: true,
				},
			}}},
		}))

		// Finish both barriers -> resets cleanly to ONBOARDING.
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountCachesCleared{
				AccountCachesCleared: &corev1.AccountCachesClearedEvent{OpId: clearCaches.OpId},
			}}},
		})
		afterPush := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_PushUnregistered{
				PushUnregistered: &corev1.PushUnregisteredEvent{OpId: unreg.OpId},
			}}},
		})
		if rc := findRuntimeChangedEffect(afterPush); rc == nil || rc.Active {
			t.Fatalf("expected AccountRuntimeChanged{active:false} after both settle, got %+v", rc)
		}
	})
}

// Guards against publishing a recovery code rotation before the user confirms saving the new code,
// leaking an unpublished recovery code across subpage changes, or losing the success notice on return to overview.
func TestAccountSecurityRecoveryRotationLifecycle(t *testing.T) {
	h := newP4ASecHarness(t, false)
	var putStateRPCs int
	h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
		switch eff.Method {
		case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
			return h.getStatesResp(eff)
		case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE:
			putStateRPCs++
			var req v1.PutSecurityStateRequest
			if err := proto.Unmarshal(eff.RequestBytes, &req); err != nil {
				t.Fatal(err)
			}
			h.states = append(h.states, req.States...)
			if len(req.Lease) > 0 {
				h.leaseRaw = req.Lease
			}
			headBytes := h.states[len(h.states)-1].State
			headState, err := devicesec.ParseState(headBytes)
			if err != nil {
				t.Fatal(err)
			}
			return okRPC(eff.OpId, &v1.PutSecurityStateResponse{
				HeadEpoch: headState.Core.Epoch,
				Head:      headBytes,
			})
		case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
			return okRPC(eff.OpId, &v1.ListDevicesResponse{
				Devices: []*v1.Device{{Id: h.selfID, Kind: v1.DeviceKind_DEVICE_KIND_CLIENT}},
			})
		default:
			return nil
		}
	}

	dispatchAction := func(act *corev1.AccountSecurityAction) {
		t.Helper()
		b := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountSecurityAction{
				AccountSecurityAction: act,
			}}},
		})
		h.pump(b)
	}

	// Open AccountSecurity and navigate to ROTATE_RECOVERY.
	h.pump(h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountSecurityOpen{
			AccountSecurityOpen: &corev1.AccountSecurityOpenAction{Subpage: corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW},
		}}},
	}))
	dispatchAction(&corev1.AccountSecurityAction{
		Kind:    corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE,
		Subpage: corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY,
	})
	vm := mustViewAccountSecurity(t, h.core)
	if vm.Subpage != corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY || !vm.CanPrepareRotation || vm.CanPublishRotation {
		t.Fatalf("unexpected initial rotate VM: subpage=%v canPrepare=%v canPublish=%v", vm.Subpage, vm.CanPrepareRotation, vm.CanPublishRotation)
	}

	// Prepare rotation -> code appears, saved checkbox defaults false, publish stays gated.
	dispatchAction(&corev1.AccountSecurityAction{
		Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_PREPARE_ROTATION,
	})
	vm = mustViewAccountSecurity(t, h.core)
	if vm.PreparedCode == "" || vm.CodeSavedChecked || vm.CanPublishRotation || vm.CanPrepareRotation {
		t.Fatalf("after PREPARE_ROTATION: code=%q saved=%v canPublish=%v canPrepare=%v", vm.PreparedCode, vm.CodeSavedChecked, vm.CanPublishRotation, vm.CanPrepareRotation)
	}

	// Attempting PUBLISH_ROTATION before confirming saved must be ignored (no RPC emitted).
	dispatchAction(&corev1.AccountSecurityAction{
		Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_PUBLISH_ROTATION,
	})
	if putStateRPCs != 0 {
		t.Fatalf("PUBLISH_ROTATION before SET_ROTATION_SAVED(true) sent %d PutSecurityState RPCs, want 0", putStateRPCs)
	}
	if vm := mustViewAccountSecurity(t, h.core); vm.PreparedCode == "" || vm.SuccessNotice != nil {
		t.Fatalf("premature publish mutated state: code=%q notice=%+v", vm.PreparedCode, vm.SuccessNotice)
	}

	// Checking saved unlocks publish.
	dispatchAction(&corev1.AccountSecurityAction{
		Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_ROTATION_SAVED,
		Flag: true,
	})
	vm = mustViewAccountSecurity(t, h.core)
	if !vm.CodeSavedChecked || !vm.CanPublishRotation {
		t.Fatalf("after SET_ROTATION_SAVED(true): saved=%v canPublish=%v", vm.CodeSavedChecked, vm.CanPublishRotation)
	}

	// Returning to OVERVIEW clears the unpublished in-memory draft without publishing.
	dispatchAction(&corev1.AccountSecurityAction{
		Kind:    corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE,
		Subpage: corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW,
	})
	vm = mustViewAccountSecurity(t, h.core)
	if vm.Subpage != corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW || vm.PreparedCode != "" || vm.CodeSavedChecked || vm.CanPublishRotation {
		t.Fatalf("return to overview must clear unpublished draft: %+v", vm)
	}
	if putStateRPCs != 0 {
		t.Fatalf("unpublished draft emitted %d PutSecurityState RPCs, want 0", putStateRPCs)
	}

	// Prepare again, confirm saved, and publish -> clears plaintext code, sets success notice, and advances epoch.
	dispatchAction(&corev1.AccountSecurityAction{
		Kind:    corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE,
		Subpage: corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_ROTATE_RECOVERY,
	})
	dispatchAction(&corev1.AccountSecurityAction{
		Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_PREPARE_ROTATION,
	})
	if mustViewAccountSecurity(t, h.core).PreparedCode == "" {
		t.Fatal("expected second prepared recovery code")
	}
	dispatchAction(&corev1.AccountSecurityAction{
		Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_ROTATION_SAVED,
		Flag: true,
	})
	dispatchAction(&corev1.AccountSecurityAction{
		Kind: corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_PUBLISH_ROTATION,
	})
	if putStateRPCs != 1 {
		t.Fatalf("PUBLISH_ROTATION sent %d PutSecurityState RPCs, want 1", putStateRPCs)
	}
	vm = mustViewAccountSecurity(t, h.core)
	if vm.PreparedCode != "" || vm.CodeSavedChecked || vm.CanPublishRotation {
		t.Fatalf("after publish draft must clear: code=%q saved=%v canPublish=%v", vm.PreparedCode, vm.CodeSavedChecked, vm.CanPublishRotation)
	}
	if vm.SuccessNotice == nil || vm.SuccessNotice.GetKey() != text.KeySecurityRecoveryCodeUpdatedThePreviousCodeAndPendingRecovery {
		t.Fatalf("unexpected SuccessNotice after publish: %+v", vm.SuccessNotice)
	}

	// Returning to OVERVIEW preserves the published success notice; closing resets cleanly.
	dispatchAction(&corev1.AccountSecurityAction{
		Kind:    corev1.AccountSecurityActionKind_ACCOUNT_SECURITY_ACTION_KIND_SET_SUBPAGE,
		Subpage: corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW,
	})
	vm = mustViewAccountSecurity(t, h.core)
	if vm.Subpage != corev1.AccountSecuritySubpage_ACCOUNT_SECURITY_SUBPAGE_OVERVIEW ||
		vm.SuccessNotice == nil || vm.SuccessNotice.GetKey() != text.KeySecurityRecoveryCodeUpdatedThePreviousCodeAndPendingRecovery {
		t.Fatalf("expected overview with preserved SuccessNotice, got subpage=%v notice=%+v", vm.Subpage, vm.SuccessNotice)
	}
	h.pump(h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_AccountSecurityClose{
			AccountSecurityClose: &corev1.AccountSecurityCloseAction{},
		}}},
	}))
}
