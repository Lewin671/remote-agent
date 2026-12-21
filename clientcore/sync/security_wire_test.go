package sync

import (
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/pqverify"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

type syncTestActor struct {
	id           string
	ed           ed25519.PrivateKey
	edP          ed25519.PublicKey
	x            *ecdh.PrivateKey
	xPub         [32]byte
	mlkem        *mlkem.DecapsulationKey768
	mlkemPub     []byte
	mlkemPubHash devicesec.Hash
	mldsaSeed    []byte
	mldsaPub     []byte
	mldsaPubHash devicesec.Hash
	// holdAgree makes pumpSecurityEffects leave key-agree effects unanswered.
	holdAgree bool
}

func newSyncTestActor(t *testing.T, tag byte) syncTestActor {
	t.Helper()
	edPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{tag}, ed25519.SeedSize))
	edPub := edPriv.Public().(ed25519.PublicKey)
	xPriv, err := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{tag + 0x50}, 32))
	if err != nil {
		t.Fatal(err)
	}
	var xp [32]byte
	copy(xp[:], xPriv.PublicKey().Bytes())
	mlkemSeed := bytes.Repeat([]byte{tag + 0x70}, mlkem.SeedSize)
	dk, err := mlkem.NewDecapsulationKey768(mlkemSeed)
	if err != nil {
		t.Fatal(err)
	}
	mlkemPub := dk.EncapsulationKey().Bytes()
	mlkemHash, err := devicesec.PQPubHashMLKEM768(mlkemPub)
	if err != nil {
		t.Fatal(err)
	}
	mldsaSeed := bytes.Repeat([]byte{tag + 0x90}, 32)
	mldsaPub, err := pqverify.PublicKeyFromSeed(mldsaSeed)
	if err != nil {
		t.Fatal(err)
	}
	mldsaHash, err := devicesec.PQPubHashMLDSA65(mldsaPub)
	if err != nil {
		t.Fatal(err)
	}
	return syncTestActor{
		id:           devicesec.ID(edPub),
		ed:           edPriv,
		edP:          edPub,
		x:            xPriv,
		xPub:         xp,
		mlkem:        dk,
		mlkemPub:     mlkemPub,
		mlkemPubHash: mlkemHash,
		mldsaSeed:    mldsaSeed,
		mldsaPub:     mldsaPub,
		mldsaPubHash: mldsaHash,
	}
}

func (a syncTestActor) agreeEffect(t *testing.T, ka *corev1.SecurityKeyAgreeEffect) []byte {
	t.Helper()
	if ka.MlkemKeyKind != corev1.SecurityKeyKind_SECURITY_KEY_KIND_UNSPECIFIED {
		hybridPriv, err := hpke.NewHybridPrivateKey(a.mlkem, a.x)
		if err != nil {
			t.Fatal(err)
		}
		recip, err := hpke.NewRecipient(ka.PeerPublic, hybridPriv, hpke.HKDFSHA256(), hpke.ExportOnly(), ka.Info)
		if err != nil {
			t.Fatal(err)
		}
		exported, err := recip.Export(string(ka.ExportLabel), 32)
		if err != nil {
			t.Fatal(err)
		}
		return exported
	}
	peer, err := ecdh.X25519().NewPublicKey(ka.PeerPublic)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := a.x.ECDH(peer)
	if err != nil {
		t.Fatal(err)
	}
	return shared
}

func (a syncTestActor) member(k devicesec.Kind) devicesec.Member {
	return devicesec.Member{ID: a.id, EdPublic: [32]byte(a.edP), XPublic: a.xPub, Kind: k, MLKemPubHash: a.mlkemPubHash}
}

func buildSyncPQState(
	t *testing.T,
	core devicesec.Core,
	secret, prevSecret []byte,
	actors map[string]syncTestActor,
	auth syncTestActor,
	authPQPub, recPQPub []byte,
) (devicesec.State, []byte) {
	t.Helper()
	core.Version = devicesec.StateVersionPQ
	slices.SortFunc(core.Members, func(a, b devicesec.Member) int { return cmp.Compare(a.ID, b.ID) })
	prepared, ch, err := devicesec.PreparePQCore(core, secret)
	if err != nil {
		t.Fatalf("PreparePQCore: %v", err)
	}
	wraps := make(map[string]devicesec.PQWrapKeyOutput, len(prepared.Members))
	for _, m := range prepared.Members {
		a, ok := actors[m.ID]
		if !ok {
			t.Fatalf("missing sync test actor %s", m.ID)
		}
		info := devicesec.GrantHPKEInfo(prepared, ch, m.ID)
		ek, err := mlkem.NewEncapsulationKey768(a.mlkemPub)
		if err != nil {
			t.Fatal(err)
		}
		xp, err := ecdh.X25519().NewPublicKey(m.XPublic[:])
		if err != nil {
			t.Fatal(err)
		}
		hpk, err := hpke.NewHybridPublicKey(ek, xp)
		if err != nil {
			t.Fatal(err)
		}
		enc, sender, err := hpke.NewSender(hpk, hpke.HKDFSHA256(), hpke.ExportOnly(), info)
		if err != nil {
			t.Fatal(err)
		}
		wk, err := sender.Export(devicesec.PQGrantExportLabel, 32)
		if err != nil {
			t.Fatal(err)
		}
		wraps[m.ID] = devicesec.PQWrapKeyOutput{Enc: enc, WrapKey: wk}
	}
	var prevSealed []byte
	if len(prevSecret) == 32 {
		prevSealed, err = devicesec.SealPQPrevSecret(secret, prevSecret, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
	}
	u, err := devicesec.NewStateForCorePQ(prepared, secret, prevSealed, wraps, authPQPub, recPQPub)
	if err != nil {
		t.Fatalf("NewStateForCorePQ: %v", err)
	}
	sb, err := u.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	u.Signature = ed25519.Sign(auth.ed, sb)
	h, err := u.Hash()
	if err != nil {
		t.Fatal(err)
	}
	u.PQSignature, err = pqverify.SignWithSeed(auth.mldsaSeed, h[:], devicesec.PQStateSigContext)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := u.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	st, err := devicesec.ParseState(raw)
	if err != nil {
		t.Fatal(err)
	}
	return st, raw
}

func buildSyncPQGenesis(t *testing.T, account string, dom devicesec.Hash, auth, rec syncTestActor, secret []byte, nowMs uint64) (devicesec.State, []byte) {
	t.Helper()
	return buildSyncPQState(t, devicesec.Core{
		Account:         account,
		Domain:          dom,
		Epoch:           1,
		ContentEpoch:    1,
		IssuedAt:        nowMs,
		AuthorityID:     auth.id,
		AuthorityPQHash: auth.mldsaPubHash,
		RecoveryEd:      [32]byte(rec.edP),
		RecoveryPQHash:  rec.mldsaPubHash,
		Members:         []devicesec.Member{auth.member(devicesec.Client)},
	}, secret, nil, map[string]syncTestActor{auth.id: auth}, auth, auth.mldsaPub, rec.mldsaPub)
}

func buildSyncPQNextState(t *testing.T, parent devicesec.State, auth syncTestActor, members []devicesec.Member, removed []string, prevSecret, secret []byte, nowMs uint64, actors map[string]syncTestActor) (devicesec.State, []byte) {
	t.Helper()
	ph, _ := parent.Hash()
	c := parent.Core
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = nowMs
	c.Members = members
	c.Removed = append(slices.Clone(parent.Core.Removed), removed...)
	slices.Sort(c.Removed)
	return buildSyncPQState(t, c, secret, prevSecret, actors, auth, nil, nil)
}

func buildSyncPQRecovery(t *testing.T, parent devicesec.State, oldRec, newAuth, newRec syncTestActor, members []devicesec.Member, secret []byte, nowMs uint64, actors map[string]syncTestActor) (devicesec.State, []byte, []byte) {
	t.Helper()
	ph, _ := parent.Hash()
	c := parent.Core
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = nowMs
	c.AuthorityID = newAuth.id
	c.AuthorityPQHash = newAuth.mldsaPubHash
	c.RecoveryEd = [32]byte(newRec.edP)
	c.RecoveryPQHash = newRec.mldsaPubHash
	c.Members = members
	c.Removed = append(slices.Clone(parent.Core.Removed), parent.Core.AuthorityID)
	slices.Sort(c.Removed)
	st, raw := buildSyncPQState(t, c, secret, nil, actors, newAuth, newAuth.mldsaPub, newRec.mldsaPub)
	stmt, err := devicesec.NewRecoveryStatement(parent, st, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	stmtSB, err := stmt.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	stmt.Signature = ed25519.Sign(oldRec.ed, stmtSB)
	stmt.PQSignature, err = pqverify.SignWithSeed(oldRec.mldsaSeed, stmtSB, devicesec.PQRecoveryContext)
	if err != nil {
		t.Fatal(err)
	}
	stmtRaw, err := stmt.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return st, raw, stmtRaw
}

func buildSyncPQLease(t *testing.T, head devicesec.State, auth syncTestActor, nowMs uint64) []byte {
	t.Helper()
	l, err := devicesec.NewLease(head, nowMs)
	if err != nil {
		t.Fatal(err)
	}
	lb, err := l.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	l.Signature = ed25519.Sign(auth.ed, lb)
	l.PQSignature, err = pqverify.SignWithSeed(auth.mldsaSeed, lb, devicesec.PQLeaseContext)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := l.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sealWireObj(
	t *testing.T,
	signer syncTestActor,
	dom devicesec.Hash,
	st devicesec.State,
	sec, seed, plain []byte,
	purpose devicesec.Purpose,
	machineID, sessionID, reqID string,
	seq uint64,
) *v1.Envelope {
	t.Helper()
	sh, _ := st.Hash()
	hdr := devicesec.Header{
		Account:      st.Core.Account,
		Domain:       dom,
		Epoch:        st.Core.Epoch,
		State:        sh,
		ContentEpoch: st.Core.ContentEpoch,
		Sender:       signer.id,
		Kind:         purpose.Kind(),
		Purpose:      purpose,
		Machine:      machineID,
		Session:      sessionID,
		Request:      reqID,
		Seq:          seq,
	}
	hb, key, nonce, err := devicesec.PrepareCiphertext(sec, seed, hdr, len(plain), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(blk)
	ct, om, err := devicesec.AssembleCiphertext(hb, nonce, aead.Seal(nil, nonce, plain, hb))
	if err != nil {
		t.Fatal(err)
	}
	ct.Origin = ed25519.Sign(signer.ed, om)
	env, err := security.ToProtoEnvelope(ct)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func applyTestSecurityRecord(e *Engine, nowMs int64, rec security.RecordUpdate) StepResult {
	effs := e.secEngine.ApplyRecord(nowMs, rec)
	res := e.Run(func(ctx *StepContext) {
		e.syncSecurityStateFromEngine(ctx, true)
	})
	return StepResult{Effects: append(effs, res.Effects...)}
}

func bootstrapTestSecurityRecord(t *testing.T, e *Engine, actor syncTestActor, nowMs int64, rec *security.PersistedRecord, token string) {
	t.Helper()
	if len(rec.DeviceMLKemPub) == 0 && len(actor.mlkemPub) == devicesec.MLKEM768PublicKeySize {
		rec = rec.Clone()
		rec.DeviceMLKemPub = slices.Clone(actor.mlkemPub)
	}
	raw, err := rec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      rec.Pin.Account,
				DeviceId:     rec.MemberID,
				Server:       rec.Server,
				InlineCrypto: true,
				Foreground:   true,
			},
		}}},
	})
	_, bootRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityAction{
			SecurityAction: &corev1.SecurityWorkflowActionEvent{
				ActionId: 1,
				Action:   &corev1.SecurityWorkflowActionEvent_Bootstrap{Bootstrap: &corev1.SecurityActionEmpty{}},
			},
		}}},
	})
	var storOp uint64
	for _, eff := range bootRes.Effects {
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil {
			storOp = st.OpId
		}
	}
	if storOp == 0 {
		t.Fatalf("expected bootstrap storage effect")
	}
	mlkemPub := actor.mlkemPub
	if len(mlkemPub) == 0 && actor.mlkem != nil {
		mlkemPub = actor.mlkem.EncapsulationKey().Bytes()
	}
	_, storRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:           storOp,
				HasDeviceEd:    true,
				DeviceEdPub:    slices.Clone(actor.edP),
				HasDeviceX:     true,
				DeviceXPub:     slices.Clone(actor.xPub[:]),
				HasDeviceMlkem: len(mlkemPub) == devicesec.MLKEM768PublicKeySize,
				DeviceMlkemPub: slices.Clone(mlkemPub),
				HasDeviceMldsa: len(actor.mldsaPub) == devicesec.MLDSA65PublicKeySize,
				DeviceMldsaPub: slices.Clone(actor.mldsaPub),
				Entries: []*corev1.SecurityStorageEntry{{
					Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
					Key:      "record",
					Revision: "rev-1",
					Data:     raw,
				}},
			},
		}}},
	})
	pumpSecurityEffects(t, e, actor, nowMs, storRes)
	if token != "" {
		e.cachedToken = token
		e.secEngine.SetAuthToken(token, nowMs+7*86_400_000)
	}
}

func pumpSecurityEffects(t *testing.T, e *Engine, actor syncTestActor, nowMs int64, initRes StepResult) ([]*corev1.Effect, []SettledCommand) {
	t.Helper()
	var allEffects []*corev1.Effect
	var allSettled []SettledCommand
	collect := func(res StepResult) {
		allEffects = append(allEffects, res.Effects...)
		allSettled = append(allSettled, res.Settled...)
	}
	collect(initRes)
	for i := 0; i < len(allEffects); i++ {
		eff := allEffects[i]
		switch k := eff.GetSecurity().GetEffect().(type) {
		case *corev1.SecurityEffect_SecurityKeySign:
			var sig []byte
			if k.SecurityKeySign.KeyKind == corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLDSA {
				var err error
				sig, err = pqverify.SignWithSeed(actor.mldsaSeed, k.SecurityKeySign.Message, k.SecurityKeySign.Context)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				sig = ed25519.Sign(actor.ed, k.SecurityKeySign.Message)
			}
			_, r := e.HandleEvent(&corev1.Event{
				NowMs: nowMs,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
					SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: k.SecurityKeySign.OpId, Signature: sig},
				}}},
			})
			collect(r)
		case *corev1.SecurityEffect_SecurityKeyAgree:
			if actor.holdAgree {
				continue
			}
			if k.SecurityKeyAgree.MlkemKeyKind != corev1.SecurityKeyKind_SECURITY_KEY_KIND_UNSPECIFIED {
				hybridPriv, err := hpke.NewHybridPrivateKey(actor.mlkem, actor.x)
				if err != nil {
					t.Fatal(err)
				}
				recip, err := hpke.NewRecipient(k.SecurityKeyAgree.PeerPublic, hybridPriv, hpke.HKDFSHA256(), hpke.ExportOnly(), k.SecurityKeyAgree.Info)
				if err != nil {
					t.Fatal(err)
				}
				exported, err := recip.Export(string(k.SecurityKeyAgree.ExportLabel), 32)
				if err != nil {
					t.Fatal(err)
				}
				_, r := e.HandleEvent(&corev1.Event{
					NowMs: nowMs,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{
						SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: k.SecurityKeyAgree.OpId, Shared: exported},
					}}},
				})
				collect(r)
				continue
			}
			peer, err := ecdh.X25519().NewPublicKey(k.SecurityKeyAgree.PeerPublic)
			if err != nil {
				t.Fatal(err)
			}
			shared, err := actor.x.ECDH(peer)
			if err != nil {
				t.Fatal(err)
			}
			_, r := e.HandleEvent(&corev1.Event{
				NowMs: nowMs,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{
					SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: k.SecurityKeyAgree.OpId, Shared: shared},
				}}},
			})
			collect(r)
		case *corev1.SecurityEffect_SecurityCryptoBatch:
			results := make([]*corev1.SecurityCryptoBatchResult, len(k.SecurityCryptoBatch.Items))
			for j, it := range k.SecurityCryptoBatch.Items {
				switch v := it.Kind.(type) {
				case *corev1.SecurityCryptoBatchItem_Verify:
					ok := len(v.Verify.PublicKey) == ed25519.PublicKeySize && ed25519.Verify(v.Verify.PublicKey, v.Verify.Message, v.Verify.Signature)
					results[j] = &corev1.SecurityCryptoBatchResult{Ok: ok}
				case *corev1.SecurityCryptoBatchItem_AeadOpen:
					blk, _ := aes.NewCipher(v.AeadOpen.Key)
					aead, _ := cipher.NewGCM(blk)
					pt, err := aead.Open(nil, v.AeadOpen.Nonce, v.AeadOpen.Ciphertext, v.AeadOpen.Aad)
					if err != nil {
						results[j] = &corev1.SecurityCryptoBatchResult{Ok: false, Error: err.Error()}
					} else {
						results[j] = &corev1.SecurityCryptoBatchResult{Ok: true, Data: pt}
					}
				case *corev1.SecurityCryptoBatchItem_AeadSeal:
					blk, _ := aes.NewCipher(v.AeadSeal.Key)
					aead, _ := cipher.NewGCM(blk)
					ct := aead.Seal(nil, v.AeadSeal.Nonce, v.AeadSeal.Plaintext, v.AeadSeal.Aad)
					results[j] = &corev1.SecurityCryptoBatchResult{Ok: true, Data: ct}
				}
			}
			_, r := e.HandleEvent(&corev1.Event{
				NowMs: nowMs,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityCryptoBatchDone{
					SecurityCryptoBatchDone: &corev1.SecurityCryptoBatchDoneEvent{OpId: k.SecurityCryptoBatch.OpId, Results: results},
				}}},
			})
			collect(r)
		}
	}
	return allEffects, allSettled
}

func TestSyncSeedDemoLockOutAndWireEndToEndFlow(t *testing.T) {
	nowMs := int64(1_700_000_000_000)

	// Part 1: SeedDemoWorld works before real security initialization.
	demoEng := NewEngine()
	demoEng.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{{MachineId: "demo-m", Online: true}},
			},
		}}},
	})
	if demoEng.MachineEntry("demo-m") == nil {
		t.Fatalf("expected SeedDemoWorld to populate demo machine before security init")
	}

	// Part 2: Real security setup locks out SeedDemoWorld forever and executes wire lists/events/commands/prefs.
	phone := newSyncTestActor(t, 1)
	machine := newSyncTestActor(t, 2)
	rec := newSyncTestActor(t, 3)
	dom := devicesec.Digest("sync-domain", []byte{1})
	sec := bytes.Repeat([]byte{0x7a}, 32)
	actors := map[string]syncTestActor{phone.id: phone, machine.id: machine}
	s0, s0Raw := buildSyncPQGenesis(t, phone.id, dom, phone, rec, sec, uint64(nowMs))
	gen, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, phone, []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}, nil, sec, sec, uint64(nowMs+10), actors)
	leaseRaw := buildSyncPQLease(t, s1, phone, uint64(nowMs+10))

	e := NewEngine()
	detEntropy := make([]byte, 4096)
	for off := 0; off < len(detEntropy); off += sha256.Size {
		var ctr [8]byte
		binary.LittleEndian.PutUint64(ctr[:], uint64(off/sha256.Size+1))
		sum := sha256.Sum256(ctr[:])
		copy(detEntropy[off:], sum[:])
	}
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 50,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy},
		}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 50,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      phone.id,
				DeviceId:     phone.id,
				InlineCrypto: false,
			},
		}}},
	})
	// Demo seeding MUST be permanently ignored once security is configured.
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 50,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{{MachineId: "blocked-demo-m", Online: true}},
			},
		}}},
	})
	if e.MachineEntry("blocked-demo-m") != nil {
		t.Fatalf("expected SeedDemoWorld to be ignored after SecurityConfig")
	}

	recRes := applyTestSecurityRecord(e, nowMs+50, security.RecordUpdate{
		NetworkGeneration: 1,
		Account:           phone.id,
		Domain:            dom[:],
		Genesis:           gen[:],
		States:            [][]byte{s0Raw, s1Raw},
		Lease:             leaseRaw,
		SelfMLKemPub:      phone.mlkemPub,
	})
	pumpSecurityEffects(t, e, phone, nowMs+50, recRes)
	if !e.security.Loaded || !e.security.IsMember || !e.security.TrustedMachines[machine.id] {
		t.Fatalf("expected security state synced, got %+v", e.security)
	}

	// Bring sync online via standard lifecycle/token/stream handshake.
	e.secEngine.SetAuthToken("tok", nowMs+3*24*3600_000)
	e.relayEpoch = "epoch-wire-1"
	_, startRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 60, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}}})
	var legID uint64
	for _, ef := range startRes.Effects {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	_, readyRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 70, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID}}}}})
	var machinesOp, sessionsOp, devicesOp uint64
	for _, ef := range readyRes.Effects {
		if r := ef.GetTransport().GetRelayRpc(); r != nil {
			switch r.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES:
				machinesOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS:
				sessionsOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				devicesOp = r.OpId
			}
		}
	}

	// Feed wire list responses with encrypted MachineMeta, SessionKey, SessionMeta (+ Checkpoint), DeviceMeta.
	mmRaw, _ := proto.Marshal((&v1.MachineMeta{Hostname: "host-a", ProtocolVersion: PeerVersion}))
	sessSeed := bytes.Repeat([]byte{0x5a}, 32)
	cpRaw, _ := proto.Marshal((&v1.LiveSnapshot{Session: &v1.Session{Id: "s1", LastSeq: 10}, Running: true}))
	smRaw, _ := proto.Marshal((&v1.Session{Id: "s1", Title: "wire session", LastSeq: 10, CurrentCheckpoint: cpRaw, Agent: v1.Agent_AGENT_CODEX}))
	dmRaw, _ := proto.Marshal((&v1.DeviceMeta{Name: "my phone"}))

	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 80,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: machinesOp,
			ResponseBytes: testrelay.MarshalListMachinesResp([]*v1.Machine{{
				Id:     machine.id,
				Online: true,
				Meta:   sealWireObj(t, machine, dom, s1, sec, nil, mmRaw, devicesec.MachineMeta, machine.id, "", "", 1),
			}}),
		}}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 80,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: sessionsOp,
			ResponseBytes: testrelay.MarshalListSessionsResp([]*v1.RemoteSession{{
				MachineId: machine.id,
				SessionId: "s1",
				LastSeq:   10,
				Key:       sealWireObj(t, machine, dom, s1, sec, nil, sessSeed, devicesec.SessionKey, machine.id, "s1", "", 1),
				Meta:      sealWireObj(t, machine, dom, s1, sec, nil, smRaw, devicesec.SessionMeta, machine.id, "s1", "", 1),
			}}, nil),
		}}}},
	})
	_, listsRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 80,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: devicesOp,
			ResponseBytes: testrelay.MarshalListDevicesResp([]*v1.Device{{
				Id:   phone.id,
				Kind: v1.DeviceKind_DEVICE_KIND_CLIENT,
				Meta: sealWireObj(t, phone, dom, s1, sec, nil, dmRaw, devicesec.DeviceMeta, "", "", phone.id, 1),
			}}),
		}}}},
	})
	pumpSecurityEffects(t, e, phone, nowMs+80, listsRes)
	if m := e.MachineEntry(machine.id); m == nil || m.Meta.GetHostname() != "host-a" {
		t.Fatalf("expected decrypted machine host-a, got %+v", m)
	}
	if s := e.SessionEntry("s1"); s == nil || s.Info.GetTitle() != "wire session" || s.Checkpoint == nil {
		t.Fatalf("expected decrypted session + checkpoint, got %+v", s)
	}

	// Unsigned demo envelopes MUST be rejected once SecurityConfigEvent has locked the engine.
	unsignedFrame := testrelay.MarshalServerFrame(&v1.ServerFrame{
		Kind: &v1.ServerFrame_MachineUpdated{
			MachineUpdated: &v1.MachineUpdated{
				Machine: &v1.Machine{
					Id:     "unsigned-fake-m",
					Online: true,
					Meta:   &v1.Envelope{Ciphertext: mustMarshal((&v1.MachineMeta{Hostname: "evil", ProtocolVersion: PeerVersion}))},
				},
			},
		},
	})
	_, unsignedRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 85,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: legID, RawServerFrame: unsignedFrame}}}},
	})
	pumpSecurityEffects(t, e, phone, nowMs+85, unsignedRes)
	if m := e.MachineEntry("unsigned-fake-m"); m != nil && (m.Meta != nil || !m.MetaBroken) {
		t.Fatalf("expected unsigned envelope to be rejected after SecurityConfig, got %+v", m)
	}

	// Watch session and feed 10 WireEvents in GET_EVENTS RelayRpcResult -> must trigger ONE CryptoBatch Verify (>8) and WriteStoredEvents.
	e.HandleEvent(&corev1.Event{NowMs: nowMs + 90, Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}}})
	b := e.Buffer("s1")
	_, cacheDone := e.HandleEvent(&corev1.Event{NowMs: nowMs + 90, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: b.activeCacheOpID, SessionId: "s1"}}}}})
	var getEventsOp uint64
	for _, ef := range cacheDone.Effects {
		if r := ef.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_EVENTS {
			getEventsOp = r.OpId
		}
	}
	if getEventsOp == 0 {
		t.Fatalf("expected GET_EVENTS RelayRpc after cache load")
	}
	stored := make([]*v1.StoredEvent, 10)
	for i := range stored {
		seq := uint64(i + 1)
		evRaw, _ := proto.Marshal((&v1.Event{Seq: seq, SessionId: "s1", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "msg"}}}))
		stored[i] = &v1.StoredEvent{
			Seq:      seq,
			Envelope: sealWireObj(t, machine, dom, s1, sec, sessSeed, evRaw, devicesec.Event, machine.id, "s1", "", seq),
		}
	}
	_, pageRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          getEventsOp,
				ResponseBytes: testrelay.MarshalGetEventsResp(stored, false),
			},
		}}},
	})
	pageEffects, _ := pumpSecurityEffects(t, e, phone, nowMs+100, pageRes)
	var sawBatchVerify, sawWriteStored bool
	for _, ef := range pageEffects {
		if cb := ef.GetSecurity().GetSecurityCryptoBatch(); cb != nil && len(cb.Items) == 10 {
			sawBatchVerify = true
		}
		if cw := ef.GetStorage().GetCacheWrite(); cw != nil && cw.GetWriteStoredEvents() != nil && len(cw.GetWriteStoredEvents().Rows) == 10 {
			sawWriteStored = true
		}
	}
	if !sawBatchVerify || !sawWriteStored || len(e.Buffer("s1").ShownEvents()) != 10 {
		t.Fatalf("expected batchVerify=%v writeStored=%v shown=%d", sawBatchVerify, sawWriteStored, len(e.Buffer("s1").ShownEvents()))
	}

	// Outbound command sealing + SealedResult validation over RelayRpc FORWARD.
	var reqID string
	cmdStep := e.Run(func(ctx *StepContext) {
		reqID, _ = e.SubmitCommand(ctx, SubmitCommandParams{
			MachineID: machine.id,
			SessionID: "s1",
			Command:   &v1.Command{Kind: &v1.Command_Interrupt{Interrupt: &v1.InterruptRequest{SessionId: "s1"}}},
		})
	})
	cmdEffs, _ := pumpSecurityEffects(t, e, phone, nowMs+110, cmdStep)
	var fwdRpc *corev1.RelayRpcEffect
	for _, ef := range cmdEffs {
		if r := ef.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			fwdRpc = r
		}
	}
	if fwdRpc == nil {
		t.Fatalf("expected FORWARD RelayRpcEffect for %s (effs=%v)", reqID, cmdEffs)
	}
	var fwdReq v1.ForwardRequest
	if err := proto.Unmarshal(fwdRpc.RequestBytes, &fwdReq); err != nil || fwdReq.Command == nil {
		t.Fatalf("expected ForwardRequest with sealed Command, err=%v", err)
	}
	prep := e.inFlightCmds[reqID]
	resRaw := mustMarshal(&v1.CommandResult{
		Outcome:         "executed",
		Reason:          "ok",
		RequestKeyHash:  prep.RequestKeyHash,
		PayloadHash:     prep.PayloadHash,
		ResultAvailable: true,
	})
	sealedRes := sealWireObj(t, machine, dom, s1, sec, nil, resRaw, devicesec.Result, machine.id, "s1", reqID, 0)
	_, outRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 120,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          fwdRpc.OpId,
				ResponseBytes: testrelay.MarshalForwardResp(fwdReq.AttemptId, "executed", "ok", sealedRes),
			},
		}}},
	})
	_, settled := pumpSecurityEffects(t, e, phone, nowMs+120, outRes)
	if len(settled) != 1 || settled[0].Category != outcome.Executed {
		t.Fatalf("expected Executed from SealedResult, got settled=%+v", settled)
	}

	// Tampered PayloadHash in SealedResult must settle as Unknown.
	var badReqID string
	badStep := e.Run(func(ctx *StepContext) {
		badReqID, _ = e.SubmitCommand(ctx, SubmitCommandParams{
			MachineID: machine.id,
			SessionID: "s1",
			Command:   &v1.Command{Kind: &v1.Command_Interrupt{Interrupt: &v1.InterruptRequest{SessionId: "s1"}}},
		})
	})
	badEffs, _ := pumpSecurityEffects(t, e, phone, nowMs+121, badStep)
	var badFwd *corev1.RelayRpcEffect
	for _, ef := range badEffs {
		if r := ef.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			badFwd = r
		}
	}
	if badFwd == nil {
		t.Fatalf("expected FORWARD RelayRpcEffect for %s", badReqID)
	}
	var badFwdReq v1.ForwardRequest
	if err := proto.Unmarshal(badFwd.RequestBytes, &badFwdReq); err != nil {
		t.Fatal(err)
	}
	badPrep := e.inFlightCmds[badReqID]
	badResRaw := mustMarshal(&v1.CommandResult{
		Outcome:         "executed",
		Reason:          "ok",
		RequestKeyHash:  badPrep.RequestKeyHash,
		PayloadHash:     bytes.Repeat([]byte{0xde}, 32),
		ResultAvailable: true,
	})
	badSealed := sealWireObj(t, machine, dom, s1, sec, nil, badResRaw, devicesec.Result, machine.id, "s1", badReqID, 0)
	_, badOutRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 125,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          badFwd.OpId,
				ResponseBytes: testrelay.MarshalForwardResp(badFwdReq.AttemptId, "executed", "ok", badSealed),
			},
		}}},
	})
	_, badSettled := pumpSecurityEffects(t, e, phone, nowMs+125, badOutRes)
	if len(badSettled) != 1 || badSettled[0].Category != outcome.Unknown {
		t.Fatalf("expected Unknown on tampered PayloadHash, got settled=%+v", badSettled)
	}

	// Prefs CAS sealing.
	prefsStep := e.Run(func(ctx *StepContext) {
		e.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: lists.PrefsOpPin, Path: "/proj/a"}, false, "")
	})
	var getPrefsOp uint64
	for _, ef := range prefsStep.Effects {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
			getPrefsOp = rpc.OpId
		}
	}
	_, casGetRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 130,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          getPrefsOp,
				ResponseBytes: testrelay.MarshalGetPrefsResp(&v1.AccountPrefsObject{ObjectId: ProjectPrefsObjectID, Revision: 0}),
			},
		}}},
	})
	casEffs, _ := pumpSecurityEffects(t, e, phone, nowMs+130, casGetRes)
	var putReqBytes []byte
	for _, ef := range casEffs {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS {
			putReqBytes = rpc.RequestBytes
		}
	}
	var putReq v1.PutAccountPrefsRequest
	if len(putReqBytes) == 0 || proto.Unmarshal(putReqBytes, &putReq) != nil || putReq.Envelope == nil {
		t.Fatalf("expected PUT_ACCOUNT_PREFS RelayRpc with sealed Envelope")
	}
}

func TestSyncWireDirectEventsSenderVerification(t *testing.T) {
	h := newDirectSyncHarness(t)
	const sid = "s-direct-wire"

	phone := h.client.syncActor()
	machine := h.daemon.syncActor()
	impostor := newSyncTestActor(t, 9)
	rec := newSyncTestActor(t, 7)

	sec := bytes.Repeat([]byte{0x6b}, 32)
	actors := map[string]syncTestActor{phone.id: phone, machine.id: machine, impostor.id: impostor}
	s0, s0Raw := buildSyncPQGenesis(t, h.account, h.domain, phone, rec, sec, uint64(h.now-1000))
	gen, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, phone, []devicesec.Member{
		phone.member(devicesec.Client),
		machine.member(devicesec.Machine),
	}, nil, sec, sec, uint64(h.now-500), actors)
	s2, s2Raw := buildSyncPQNextState(t, s1, phone, []devicesec.Member{
		phone.member(devicesec.Client),
		machine.member(devicesec.Machine),
		impostor.member(devicesec.Client),
	}, nil, sec, sec, uint64(h.now-400), actors)
	s2Hash, _ := s2.Hash()
	leaseRaw := buildSyncPQLease(t, s2, phone, uint64(h.now-400))

	h.headHash = s2Hash
	psk, err := peerwire.DerivePeerPSK(sec, h.domain, s2Hash)
	if err != nil {
		t.Fatal(err)
	}
	h.codec, err = peerwire.NewCodec(h.account, h.domain, s2Hash, s2.Core.Epoch, uint64(PeerVersion), psk)
	if err != nil {
		t.Fatal(err)
	}

	// Provide deterministic non-repeating OS entropy, bring up main leg, configure transport + wire security.
	detEntropy := make([]byte, 4096)
	for off := 0; off < len(detEntropy); off += sha256.Size {
		var ctr [8]byte
		binary.LittleEndian.PutUint64(ctr[:], uint64(off/sha256.Size+100))
		sum := sha256.Sum256(ctr[:])
		copy(detEntropy[off:], sum[:])
	}
	h.step(&corev1.Event{Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy}}}}})

	h.eng.secEngine.SetAuthToken("tok-1", h.now+3*24*3600_000)
	startRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}},
	})
	var legID uint64
	for _, ef := range startRes.Effects {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	h.step(&corev1.Event{Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: h.now}}}}})
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{
				Supported:       true,
				Account:         h.account,
				ProtocolVersion: PeerVersion,
				ServerHost:      "127.0.0.1",
				PlatformAgent:   "TestBrowser/1.0",
			},
		}}},
	})
	h.step(&corev1.Event{Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
		SecurityConfig: &corev1.SecurityConfigEvent{Account: h.account, DeviceId: phone.id},
	}}}})

	// Drive unified S5 Security* handshake.
	var signalsToDaemon [][]byte
	var daemonToClient [][]byte
	type pcRec struct {
		sdp       []byte
		remote    []byte
		connected bool
	}
	clientPCs := map[uint64]*pcRec{}
	daemonPCs := map[uint64]*pcRec{}
	daemonInst := make([]byte, 16)
	daemonBoot := make([]byte, 32)
	for i := range daemonInst {
		daemonInst[i] = byte(10 + i)
		daemonBoot[i] = byte(40 + i)
	}
	daemonPub := peerwire.Public{ID: []byte(h.daemon.id), Role: 2, Instance: daemonInst, Boot: daemonBoot, Sign: h.daemon.signPub[:], Box: h.daemon.xPub[:]}
	clientMember := peerwire.Public{ID: []byte(h.client.id), Role: 1, Sign: h.client.signPub[:], Box: h.client.xPub[:]}
	var daemonCapSent bool

	var handleDaemonEffs func([]linkcore.Effect)
	handleDaemonEffs = func(effs []linkcore.Effect) {
		for _, e := range effs {
			switch e := e.(type) {
			case linkcore.SignFrame:
				sig := ed25519.Sign(h.daemon.signPriv, e.Message)
				handleDaemonEffs(h.daemonSec.Handle(linkcore.FrameSigned{Op: e.Op, Signature: sig}, uint64(h.now)))
			case linkcore.TransmitFrame:
				daemonToClient = append(daemonToClient, e.Raw)
			case linkcore.CreatePC:
				daemonPCs[e.ID] = &pcRec{}
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCCreated{ID: e.ID, OK: true}, uint64(h.now)))
			case linkcore.DescribePC:
				sdp := testDirectSDP(int(e.ID) + 200)
				daemonPCs[e.ID].sdp = sdp
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCDescribed{ID: e.ID, SDP: sdp, OK: true}, uint64(h.now)))
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCLocalCandidate{ID: e.ID, Candidate: []byte("candidate:1 1 udp 2130706431 203.0.113.9 50001 typ srflx"), Valid: true}, uint64(h.now)))
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCLocalCandidate{ID: e.ID, End: true, Valid: true}, uint64(h.now)))
			case linkcore.SetRemotePC:
				daemonPCs[e.ID].remote = e.SDP
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCRemoteSet{ID: e.ID, OK: true}, uint64(h.now)))
			case linkcore.AddCandidatesPC:
				handleDaemonEffs(h.daemonSec.Handle(linkcore.PCCandidatesAdded{ID: e.ID, OK: true}, uint64(h.now)))
			case linkcore.HandleControl:
				if e.Frame.Type == 15 {
					handleDaemonEffs(h.daemonSec.Handle(linkcore.ControlHandled{Op: e.Op, Type: 4, Body: directAckPayload(e.Frame)}, uint64(h.now)))
				} else {
					handleDaemonEffs(h.daemonSec.Handle(linkcore.ControlHandled{Op: e.Op, Type: 0}, uint64(h.now)))
				}
			case linkcore.ConfirmPC:
				if !daemonCapSent && e.Use == 1 {
					daemonCapSent = true
					mc := peerwire.PB(peerwire.U(2, 1), peerwire.U(13, 1), peerwire.U(23, 65536))
					cap14 := peerwire.PB(peerwire.B(1, make([]byte, 16)), peerwire.B(2, mc), peerwire.U(3, uint64(h.now+60_000)))
					handleDaemonEffs(h.daemonSec.Handle(linkcore.QueueControl{Type: 14, Body: cap14}, uint64(h.now)))
					cap1 := peerwire.PB(peerwire.B(1, make([]byte, 16)), peerwire.U(2, 15), peerwire.U(4, uint64(h.now+60_000)), peerwire.U(5, 1), peerwire.U(6, 1048576))
					handleDaemonEffs(h.daemonSec.Handle(linkcore.QueueControl{Type: 1, Body: cap1}, uint64(h.now)))
				}
			}
		}
	}

	var drainEffects func([]*corev1.Effect)
	drainEffects = func(effs []*corev1.Effect) {
		for _, eff := range effs {
			switch _dom := eff.GetDomain().(type) {
			case *corev1.Effect_Security:
				switch k := _dom.Security.GetEffect().(type) {
				case *corev1.SecurityEffect_SecurityKeySign:
					sig := ed25519.Sign(phone.ed, k.SecurityKeySign.Message)
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: k.SecurityKeySign.OpId, Signature: sig}}}},
					}).Effects)
				case *corev1.SecurityEffect_SecurityKeyAgree:
					shared := phone.agreeEffect(t, k.SecurityKeyAgree)
					stepRes := h.step(&corev1.Event{
						Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: k.SecurityKeyAgree.OpId, Shared: shared}}}},
					})
					if k.SecurityKeyAgree.MlkemKeyKind == corev1.SecurityKeyKind_SECURITY_KEY_KIND_UNSPECIFIED && (stepRes.Dirty.SyncState || stepRes.Dirty.Home) {
						t.Fatalf("expected peer X25519 SecurityKeyAgreed not to mark SyncState/Home dirty when membership unchanged, got %+v", stepRes.Dirty)
					}
					drainEffects(stepRes.Effects)
				}
			case *corev1.Effect_Transport:
				switch k := _dom.Transport.GetEffect().(type) {
				case *corev1.TransportEffect_DirectSignalSend:
					var pf v1.PeerFrame
					if err := proto.Unmarshal(k.DirectSignalSend.RawPeerFrame, &pf); err != nil {
						t.Fatalf("unmarshal RawPeerFrame: %v", err)
					}
					dpf := pf.GetDirectedPeerFrame()
					raw := peerwire.PB(
						peerwire.B(1, []byte(h.client.id)),
						peerwire.B(2, dpf.ToDevice),
						peerwire.U(3, uint64(dpf.FrameClass)),
						peerwire.B(4, dpf.FrameId),
						peerwire.B(5, dpf.Sealed),
					)
					signalsToDaemon = append(signalsToDaemon, raw)
				case *corev1.TransportEffect_DirectPcCreate:
					c := k.DirectPcCreate
					clientPCs[c.PcId] = &pcRec{}
					if transport.Use(c.Use) == transport.UseRead {
						h.readPCID = c.PcId
					} else if transport.Use(c.Use) == transport.UseBulk {
						h.bulkPCID = c.PcId
					}
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcCreated{DirectPcCreated: &corev1.DirectPcCreatedEvent{PcId: c.PcId, Ok: true}}}},
					}).Effects)
				case *corev1.TransportEffect_DirectPcDescribe:
					d := k.DirectPcDescribe
					sdp := testDirectSDP(int(d.PcId))
					clientPCs[d.PcId].sdp = sdp
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcDescription{DirectPcDescription: &corev1.DirectPcDescriptionEvent{PcId: d.PcId, Sdp: sdp, Ok: true}}}},
					}).Effects)
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcLocalCandidate{DirectPcLocalCandidate: &corev1.DirectPcLocalCandidateEvent{PcId: d.PcId, Candidate: "candidate:1 1 udp 2130706431 203.0.113.5 50000 typ srflx"}}}},
					}).Effects)
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcLocalCandidate{DirectPcLocalCandidate: &corev1.DirectPcLocalCandidateEvent{PcId: d.PcId, EndOfCandidates: true}}}},
					}).Effects)
				case *corev1.TransportEffect_DirectPcSetRemote:
					sr := k.DirectPcSetRemote
					clientPCs[sr.PcId].remote = sr.Sdp
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcRemoteSet{DirectPcRemoteSet: &corev1.DirectPcRemoteSetEvent{PcId: sr.PcId, Ok: true}}}},
					}).Effects)
				case *corev1.TransportEffect_DirectPcAddCandidates:
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcCandidatesAdded{DirectPcCandidatesAdded: &corev1.DirectPcCandidatesAddedEvent{PcId: k.DirectPcAddCandidates.PcId, Ok: true}}}},
					}).Effects)
				case *corev1.TransportEffect_DirectDcReadStats:
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcStats{DirectDcStats: &corev1.DirectDcStatsEvent{
							PcId: k.DirectDcReadStats.PcId,
							Report: &corev1.DirectStatsReport{
								DtlsState: "connected",
								DcState:   "open",
								Pairs: []*corev1.DirectStatsPair{
									{LocalType: corev1.DirectCandType_DIRECT_CAND_TYPE_SRFLX, LocalFamily: corev1.DirectCandFamily_DIRECT_CAND_FAMILY_V4, RemoteType: corev1.DirectCandType_DIRECT_CAND_TYPE_SRFLX, RemoteFamily: corev1.DirectCandFamily_DIRECT_CAND_FAMILY_V4, Nominated: true, State: "succeeded", RequestsSent: 3, ResponsesReceived: 3, CurrentRttSeconds: 0.012, HasCurrentRtt: true},
								},
							},
						}}}},
					}).Effects)
				}
			}

		}
	}

	drainEffects(applyTestSecurityRecord(h.eng, h.now, security.RecordUpdate{
		NetworkGeneration: 1,
		Account:           h.account,
		Domain:            h.domain[:],
		Genesis:           gen[:],
		States:            [][]byte{s0Raw, s1Raw, s2Raw},
		Lease:             leaseRaw,
		SelfMLKemPub:      phone.mlkemPub,
	}).Effects)
	if !h.eng.security.Loaded || !h.eng.security.IsMember {
		t.Fatalf("security record not active: sec=%+v", h.eng.security)
	}

	for step := 0; step < 40 && !h.eng.ensureTransportCoord().Ready(h.now, machine.id, transport.Hint{Use: transport.UseRead}); step++ {
		for len(signalsToDaemon) > 0 {
			raw := signalsToDaemon[0]
			signalsToDaemon = signalsToDaemon[1:]
			if h.daemonSec == nil {
				opened, err := h.codec.Open(raw, clientMember, daemonPub, h.daemon.agree(h.client.xPub), uint64(h.now))
				if err != nil {
					t.Fatalf("daemon open initial: %v", err)
				}
				sess, initEffs, err := linkcore.NewSession(linkcore.SessionConfig{
					Self: daemonPub,
					Peer: peerwire.Public{
						ID:       []byte(h.client.id),
						Role:     1,
						Instance: opened.Context.SenderInstance,
						Boot:     opened.Context.SenderBoot,
						Sign:     h.client.signPub[:],
						Box:      h.client.xPub[:],
					},
					Shared:     h.daemon.agree(h.client.xPub),
					Codec:      h.codec,
					Connection: opened.Context.Connection,
					Deadline:   opened.Context.Deadline,
					Entropy:    rand.Reader,
					Allow:      func() bool { return true },
				}, false, uint64(h.now))
				if err != nil {
					t.Fatal(err)
				}
				h.daemonSec = sess
				handleDaemonEffs(initEffs)
			}
			handleDaemonEffs(h.daemonSec.Handle(linkcore.FrameReceived{Raw: raw}, uint64(h.now)))
		}
		for len(daemonToClient) > 0 {
			raw := daemonToClient[0]
			daemonToClient = daemonToClient[1:]
			rawFrame := protowire.AppendBytes(protowire.AppendTag(nil, 11, protowire.BytesType), raw)
			drainEffects(h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: legID, RawServerFrame: rawFrame}}}},
			}).Effects)
		}
		for pcID, cpc := range clientPCs {
			for dID, dpc := range daemonPCs {
				if !cpc.connected && !dpc.connected && cpc.sdp != nil && string(dpc.remote) == string(cpc.sdp) && dpc.sdp != nil && string(cpc.remote) == string(dpc.sdp) {
					cpc.connected, dpc.connected = true, true
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcState{DirectPcState: &corev1.DirectPcStateEvent{PcId: pcID, Kind: corev1.DirectStateKind_DIRECT_STATE_KIND_CONN, Value: "connected"}}}},
					}).Effects)
					drainEffects(h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcState{DirectDcState: &corev1.DirectDcStateEvent{PcId: pcID, Open: true}}}},
					}).Effects)
					handleDaemonEffs(h.daemonSec.Handle(linkcore.PCStateChanged{ID: dID, State: linkcore.PCConnected, Valid: true}, uint64(h.now)))
				}
			}
		}
		h.now += 25
		engAt, engOK, sessAt, sessOK := h.eng.ensureTransportCoord().NextTimers(h.now)
		if engOK && h.now >= engAt {
			drainEffects(h.step(&corev1.Event{
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{
					TimerId: h.eng.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE}].id,
					Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE,
				}}}},
			}).Effects)
		}
		if sessOK && h.now >= sessAt {
			drainEffects(h.step(&corev1.Event{
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{
					TimerId: h.eng.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_SESSION}].id,
					Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_SESSION,
				}}}},
			}).Effects)
		}
		if h.daemonSec != nil {
			handleDaemonEffs(h.daemonSec.Handle(linkcore.Tick{}, uint64(h.now)))
		}
	}
	if !h.eng.ensureTransportCoord().Ready(h.now, machine.id, transport.Hint{Use: transport.UseRead}) || h.readPCID == 0 {
		t.Fatalf("expected direct path ready after S5 handshake, pcID=%d status=%+v", h.readPCID, h.eng.ensureTransportCoord().Status(h.now, machine.id))
	}

	// Deliver sealed WireMachines + WireSessions, watch session, then verify sender checks on DirectEventsReceived.
	mmRaw, _ := proto.Marshal((&v1.MachineMeta{Hostname: "ws-direct", ProtocolVersion: PeerVersion}))
	sessSeed := bytes.Repeat([]byte{0x42}, 32)
	smRaw, _ := proto.Marshal((&v1.Session{Id: sid, Cwd: "/tmp/proj", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING, LastSeq: 1}))
	refreshStep := h.eng.Run(func(ctx *StepContext) {
		h.eng.startRefresh(ctx)
	})
	var mOp, sOp, dOp uint64
	for _, ef := range refreshStep.Effects {
		if r := ef.GetTransport().GetRelayRpc(); r != nil {
			switch r.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES:
				mOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS:
				sOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				dOp = r.OpId
			}
		}
	}
	h.eng.HandleEvent(&corev1.Event{
		NowMs: h.now,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: mOp,
			ResponseBytes: testrelay.MarshalListMachinesResp([]*v1.Machine{{
				Id:     machine.id,
				Online: true,
				Meta:   sealWireObj(t, machine, h.domain, s2, sec, nil, mmRaw, devicesec.MachineMeta, machine.id, "", "", 1),
			}}),
		}}}},
	})
	h.eng.HandleEvent(&corev1.Event{
		NowMs: h.now,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: sOp,
			ResponseBytes: testrelay.MarshalListSessionsResp([]*v1.RemoteSession{{
				MachineId: machine.id,
				SessionId: sid,
				LastSeq:   1,
				Key:       sealWireObj(t, machine, h.domain, s2, sec, nil, sessSeed, devicesec.SessionKey, machine.id, sid, "", 1),
				Meta:      sealWireObj(t, machine, h.domain, s2, sec, nil, smRaw, devicesec.SessionMeta, machine.id, sid, "", 1),
			}}, nil),
		}}}},
	})
	_, listsRes := h.eng.HandleEvent(&corev1.Event{
		NowMs: h.now,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          dOp,
			ResponseBytes: testrelay.MarshalListDevicesResp(nil),
		}}}},
	})
	pumpSecurityEffects(t, h.eng, phone, h.now, listsRes)
	h.step(&corev1.Event{Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: sid, Watched: true}}}}})
	b := h.eng.Buffer(sid)
	h.step(&corev1.Event{Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: b.activeCacheOpID, SessionId: sid}}}}})

	evRaw, _ := proto.Marshal((&v1.Event{Seq: 1, SessionId: sid, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "direct"}}}))
	badEnv := sealWireObj(t, impostor, h.domain, s2, sec, sessSeed, evRaw, devicesec.Event, machine.id, sid, "", 1)
	badRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        h.readPCID,
				RawEnvelope: mustMarshal(badEnv),
			},
		}}},
	})
	pumpSecurityEffects(t, h.eng, phone, h.now, badRes)
	if buf := h.eng.Buffer(sid); buf != nil && buf.PrefixLen() != 0 {
		t.Fatalf("expected wire direct event from non-machine signer to be rejected, got PrefixLen=%d", buf.PrefixLen())
	}

	goodEnv := sealWireObj(t, machine, h.domain, s2, sec, sessSeed, evRaw, devicesec.Event, machine.id, sid, "", 1)
	goodRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        h.readPCID,
				RawEnvelope: mustMarshal(goodEnv),
			},
		}}},
	})
	pumpSecurityEffects(t, h.eng, phone, h.now, goodRes)
	if buf := h.eng.Buffer(sid); buf == nil || buf.PrefixLen() != 1 {
		t.Fatalf("expected wire direct event from trusted machine to ingest seq 1, got %v", buf)
	}

	// When bootstrapped workflow SyncStates fails on CoordAuthorize, activeSecOpID resets and authorizing closes cleanly.
	bootstrapTestSecurityRecord(t, h.eng, phone, h.now, &security.PersistedRecord{
		Pin:      devicesec.Pin{Account: h.account, Domain: h.domain, Genesis: gen},
		MemberID: phone.id,
		Member:   true,
		Server:   "https://relay.example.com",
		States:   [][]byte{s0Raw, s1Raw, s2Raw},
		Lease:    leaseRaw,
		FloorMs:  h.now,
	}, "tok-auth")
	authEffs := h.eng.Run(func(ctx *StepContext) {
		h.eng.emitCoordEffects(ctx, []transport.CoordEffect{transport.CoordAuthorize{}})
	}).Effects
	var rpcOp uint64
	for _, eff := range authEffs {
		if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			rpcOp = sr.OpId
		}
	}
	if rpcOp == 0 || h.eng.activeSecOpID == 0 {
		t.Fatalf("expected CoordAuthorize with bootstrapped secEngine to emit RelayRpc GET_SECURITY_STATES, got rpcOp=%d activeSecOpID=%d", rpcOp, h.eng.activeSecOpID)
	}
	// Stale RelayRpcResultEvent must not clear activeSecOpID.
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               999999,
				DiagnosticMessage:  "stale",
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
			},
		}}},
	})
	if h.eng.activeSecOpID == 0 {
		t.Fatalf("expected stale RelayRpcResultEvent to be ignored cleanly")
	}
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               rpcOp,
				DiagnosticMessage:  "sync failed",
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
			},
		}}},
	})
	if h.eng.activeSecOpID != 0 {
		t.Fatalf("expected failed RelayRpcResultEvent to clear activeSecOpID, got %d", h.eng.activeSecOpID)
	}
}

func TestInitializedSyncFailureClosesAuthorizingGate(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	phone := newSyncTestActor(t, 1)
	machine := newSyncTestActor(t, 2)
	rec := newSyncTestActor(t, 3)
	dom := devicesec.Digest("sync-auth-domain", []byte{2})
	sec := bytes.Repeat([]byte{0x6c}, 32)
	actors := map[string]syncTestActor{phone.id: phone, machine.id: machine}
	s0, s0Raw := buildSyncPQGenesis(t, phone.id, dom, phone, rec, sec, uint64(nowMs))
	gen, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, phone, []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}, nil, sec, sec, uint64(nowMs+10), actors)
	leaseRaw := buildSyncPQLease(t, s1, phone, uint64(nowMs+10))

	e := NewEngine()
	detEntropy := make([]byte, 2048)
	for off := range detEntropy {
		detEntropy[off] = byte(off*17 + 3)
	}
	e.HandleEvent(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy}}}}})
	bootstrapTestSecurityRecord(t, e, phone, nowMs, &security.PersistedRecord{
		Pin:      devicesec.Pin{Account: phone.id, Domain: dom, Genesis: gen},
		MemberID: phone.id,
		Member:   true,
		Server:   "https://relay.example.com",
		States:   [][]byte{s0Raw, s1Raw},
		Lease:    leaseRaw,
		FloorMs:  nowMs + 60_000,
	}, "tok-auth-gate")
	if _, ok := e.secEngine.CoordInfo(); !ok {
		t.Fatal("expected initialized CoordInfo() to be true")
	}

	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 5,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{
				Supported:       true,
				Account:         phone.id,
				ProtocolVersion: PeerVersion,
				ServerHost:      "127.0.0.1",
				PlatformAgent:   "TestBrowser/1.0",
			},
		}}},
	})
	e.secEngine.SetAuthToken("tok-auth-gate", nowMs+3*24*3600_000)
	_, startRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 10, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}}})
	_, fgRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 10, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND}}}}})
	var legID uint64
	var initSyncOp uint64
	for _, effs := range [][]*corev1.Effect{startRes.Effects, fgRes.Effects} {
		for _, ef := range effs {
			if os := ef.GetTransport().GetOpenStream(); os != nil {
				legID = os.LegId
			}
			if sr := ef.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
				initSyncOp = sr.OpId
			}
		}
	}
	if initSyncOp != 0 {
		respBytes, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: 2})
		_, initSyncRes := e.HandleEvent(&corev1.Event{
			NowMs:  nowMs + 15,
			MonoMs: 15,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:          initSyncOp,
					ResponseBytes: respBytes,
				},
			}}},
		})
		pumpSecurityEffects(t, e, phone, nowMs+15, initSyncRes)
	}
	_, streamRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 20, MonoMs: 20, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID}}}}})
	pumpSecurityEffects(t, e, phone, nowMs+20, streamRes)

	// Drain until transport proof expires past FreshMs so DIRECT_ENGINE emits CoordAuthorize -> GET_SECURITY_STATES.
	_, tick1 := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 25_000,
		MonoMs: 25_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: e.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE}].id,
				Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE,
			},
		}}},
	})
	var rpcOp1 uint64
	for _, ef := range tick1.Effects {
		if sr := ef.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			rpcOp1 = sr.OpId
		}
	}
	if rpcOp1 == 0 {
		t.Fatal("expected DIRECT_ENGINE tick via CoordAuthorize to emit GET_SECURITY_STATES RelayRpc")
	}

	// Simulate transient SyncStates failure on already-initialized client.
	_, errRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 25_100,
		MonoMs: 25_100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               rpcOp1,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
				DiagnosticMessage:  "transient sync failure",
			},
		}}},
	})
	pumpSecurityEffects(t, e, phone, nowMs+25_100, errRes)

	// Without Fix 4, OnAuthorizeDone(now, false) was skipped when CoordInfo()==true, locking authorizing=true forever.
	_, tick2 := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 40_000,
		MonoMs: 40_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: e.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE}].id,
				Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE,
			},
		}}},
	})
	var rpcOp2 uint64
	for _, ef := range tick2.Effects {
		if sr := ef.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			rpcOp2 = sr.OpId
		}
	}
	if rpcOp2 == 0 || rpcOp2 == rpcOp1 {
		t.Fatal("expected failed SyncStates on initialized client to release authorizing gate so next tick retries")
	}
}

func TestCommandRetryResealsEnvelopeAfterContentEpochRotation(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	phone := newSyncTestActor(t, 1)
	machine := newSyncTestActor(t, 2)
	rec := newSyncTestActor(t, 3)
	dom := devicesec.Digest("cmd-reseal-domain", []byte{3})
	sec1 := bytes.Repeat([]byte{0x41}, 32)
	sec2 := bytes.Repeat([]byte{0x42}, 32)
	actors := map[string]syncTestActor{phone.id: phone, machine.id: machine}
	s0, s0Raw := buildSyncPQGenesis(t, phone.id, dom, phone, rec, sec1, uint64(nowMs))
	gen, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, phone, []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}, nil, sec1, sec1, uint64(nowMs+10), actors)
	s1Hash, _ := s1.Hash()
	lease1Raw := buildSyncPQLease(t, s1, phone, uint64(nowMs+10))

	e := NewEngine()
	detEntropy := make([]byte, 4096)
	for off := range detEntropy {
		detEntropy[off] = byte(off*29 + 7)
	}
	e.HandleEvent(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy}}}}})
	bootstrapTestSecurityRecord(t, e, phone, nowMs, &security.PersistedRecord{
		Pin:      devicesec.Pin{Account: phone.id, Domain: dom, Genesis: gen},
		MemberID: phone.id,
		Member:   true,
		Server:   "https://relay.example.com",
		States:   [][]byte{s0Raw, s1Raw},
		Lease:    lease1Raw,
		FloorMs:  nowMs,
	}, "tok-cmd-reseal")

	e.secEngine.SetAuthToken("tok-cmd-reseal", nowMs+3*24*3600_000)
	e.relayEpoch = "epoch-reseal-1"
	_, startRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 10, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}}})
	e.HandleEvent(&corev1.Event{NowMs: nowMs + 10, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND}}}}})
	var legID uint64
	for _, ef := range startRes.Effects {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	_, readyRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 20, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID}}}}})
	var mOp, sOp, dOp uint64
	for _, ef := range readyRes.Effects {
		if r := ef.GetTransport().GetRelayRpc(); r != nil {
			switch r.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES:
				mOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS:
				sOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				dOp = r.OpId
			}
		}
	}
	mmRaw, _ := proto.Marshal((&v1.MachineMeta{Hostname: "host-reseal", ProtocolVersion: PeerVersion}))
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 25,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: mOp,
			ResponseBytes: testrelay.MarshalListMachinesResp([]*v1.Machine{{
				Id:     machine.id,
				Online: true,
				Meta:   sealWireObj(t, machine, dom, s1, sec1, nil, mmRaw, devicesec.MachineMeta, machine.id, "", "", 1),
			}}),
		}}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 25,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          sOp,
			ResponseBytes: testrelay.MarshalListSessionsResp(nil, nil),
		}}}},
	})
	_, listsRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 25,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          dOp,
			ResponseBytes: testrelay.MarshalListDevicesResp(nil),
		}}}},
	})
	pumpSecurityEffects(t, e, phone, nowMs+25, listsRes)

	// Initial command is sealed under content epoch s1.Core.ContentEpoch.
	var reqID string
	subRes := e.Run(func(ctx *StepContext) {
		reqID, _ = e.SubmitCommand(ctx, SubmitCommandParams{
			MachineID: machine.id,
			SessionID: "s1",
			Command:   &v1.Command{Kind: &v1.Command_Interrupt{Interrupt: &v1.InterruptRequest{SessionId: "s1"}}},
		})
	})
	eff1, _ := pumpSecurityEffects(t, e, phone, nowMs+30, subRes)
	var fwd1 *corev1.RelayRpcEffect
	for _, ef := range eff1 {
		if r := ef.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			fwd1 = r
		}
	}
	if fwd1 == nil {
		t.Fatalf("expected initial FORWARD RelayRpcEffect (effs=%v)", eff1)
	}
	var fwdReq1 v1.ForwardRequest
	if err := proto.Unmarshal(fwd1.RequestBytes, &fwdReq1); err != nil || fwdReq1.Command == nil {
		t.Fatalf("unmarshal initial ForwardRequest: %v", err)
	}
	ct1, err := security.FromProtoEnvelope(testrelay.FromStdEnv(fwdReq1.Command))
	if err != nil {
		t.Fatalf("parse initial envelope: %v", err)
	}
	hdr1, err := devicesec.ParseHeader(ct1.Header)
	if err != nil {
		t.Fatalf("parse initial header: %v", err)
	}
	if hdr1.ContentEpoch != s1.Core.ContentEpoch || hdr1.State != s1Hash {
		t.Fatalf("expected initial seal at epoch=%d head=%x, got epoch=%d head=%x", s1.Core.ContentEpoch, s1Hash, hdr1.ContentEpoch, hdr1.State)
	}

	// Transient transport failure on Forward schedules TIMER_KIND_COMMAND_RETRY.
	_, failRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 40,
		MonoMs: 40,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               fwd1.OpId,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT,
				DiagnosticMessage:  "timeout",
			},
		}}},
	})
	var retryDelay int64
	var retryTimerID uint64
	for _, ef := range failRes.Effects {
		if st := ef.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_COMMAND_RETRY {
			retryDelay = st.DelayMs
			retryTimerID = st.TimerId
		}
	}
	if retryDelay <= 0 || retryTimerID == 0 {
		t.Fatalf("expected TIMER_KIND_COMMAND_RETRY after unavailable transport outcome, got %+v", failRes.Effects)
	}

	// Before retry fires, rotate content epoch via a new membership state s2 + sec2.
	extra := newSyncTestActor(t, 4)
	actors[extra.id] = extra
	s2, s2Raw := buildSyncPQNextState(t, s1, phone, []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine), extra.member(devicesec.Client)}, nil, sec1, sec2, uint64(nowMs+50), actors)
	s2Hash, _ := s2.Hash()
	if s2.Core.ContentEpoch == s1.Core.ContentEpoch {
		t.Fatalf("expected rotated ContentEpoch > %d", s1.Core.ContentEpoch)
	}
	lease2Raw := buildSyncPQLease(t, s2, phone, uint64(nowMs+50))
	recRes := applyTestSecurityRecord(e, nowMs+50, security.RecordUpdate{
		NetworkGeneration: 1,
		Account:           phone.id,
		Domain:            dom[:],
		Genesis:           gen[:],
		States:            [][]byte{s0Raw, s1Raw, s2Raw},
		Lease:             lease2Raw,
		SelfMLKemPub:      phone.mlkemPub,
	})
	pumpSecurityEffects(t, e, phone, nowMs+50, recRes)

	// Fire retry timer -> must preserve RequestId/DeadlineMs/CommandBytes while resealing for s2.ContentEpoch.
	_, retryStep := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 40 + retryDelay,
		MonoMs: 40 + retryDelay,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{TimerId: retryTimerID, Kind: corev1.TimerKind_TIMER_KIND_COMMAND_RETRY, Key: reqID}}}},
	})
	eff2, _ := pumpSecurityEffects(t, e, phone, nowMs+40+retryDelay, retryStep)
	var fwd2 *corev1.RelayRpcEffect
	for _, ef := range eff2 {
		if r := ef.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			fwd2 = r
		}
	}
	if fwd2 == nil {
		t.Fatalf("expected retried FORWARD RelayRpcEffect")
	}
	var fwdReq2 v1.ForwardRequest
	if err := proto.Unmarshal(fwd2.RequestBytes, &fwdReq2); err != nil || fwdReq2.Command == nil {
		t.Fatalf("unmarshal retried ForwardRequest: %v", err)
	}
	ct2, err := security.FromProtoEnvelope(testrelay.FromStdEnv(fwdReq2.Command))
	if err != nil {
		t.Fatalf("parse retried envelope: %v", err)
	}
	hdr2, err := devicesec.ParseHeader(ct2.Header)
	if err != nil {
		t.Fatalf("parse retried header: %v", err)
	}
	if hdr2.ContentEpoch != s2.Core.ContentEpoch || hdr2.State != s2Hash {
		t.Fatalf("expected retried envelope resealed at epoch=%d head=%x, got epoch=%d head=%x", s2.Core.ContentEpoch, s2Hash, hdr2.ContentEpoch, hdr2.State)
	}
}

func TestSessionByIDDecryptFailureIsRetryableNotMissing(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	phone := newSyncTestActor(t, 11)
	machine := newSyncTestActor(t, 12)
	rec := newSyncTestActor(t, 13)
	dom := devicesec.Digest("sync-session-by-id", []byte{2})
	sec := bytes.Repeat([]byte{0x55}, 32)
	actors := map[string]syncTestActor{phone.id: phone, machine.id: machine}
	s0, s0Raw := buildSyncPQGenesis(t, phone.id, dom, phone, rec, sec, uint64(nowMs))
	gen, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, phone, []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}, nil, sec, sec, uint64(nowMs+10), actors)
	leaseRaw := buildSyncPQLease(t, s1, phone, uint64(nowMs+10))

	e := NewEngine()
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 20,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{Account: phone.id, DeviceId: phone.id, InlineCrypto: true},
		}}},
	})
	recRes := applyTestSecurityRecord(e, nowMs+20, security.RecordUpdate{
		NetworkGeneration: 1,
		Account:           phone.id,
		Domain:            dom[:],
		Genesis:           gen[:],
		States:            [][]byte{s0Raw, s1Raw},
		Lease:             leaseRaw,
		SelfMLKemPub:      phone.mlkemPub,
	})
	pumpSecurityEffects(t, e, phone, nowMs+20, recRes)

	// Start sync so e.running == true.
	e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 30,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}},
	})

	fetchOp := func(sid string) uint64 {
		prev, ctx := e.BeginStep()
		e.LookupSessionIfMissing(ctx, sid)
		res := e.EndStep(prev, ctx)
		for _, ef := range res.Effects {
			if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS {
				return rpc.OpId
			}
		}
		t.Fatalf("expected LIST_REMOTE_SESSIONS RelayRpc for %s", sid)
		return 0
	}

	// 1. Server returns empty list with no error -> missing (LookupFailed=true, LookupErrorText=nil).
	opEmpty := fetchOp("s-missing")
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 50,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          opEmpty,
			ResponseBytes: testrelay.MarshalListSessionsResp(nil, nil),
		}}}},
	})
	snapMissing := e.SessionSnapshot("s-missing")
	if !snapMissing.LookupFailed || !snapMissing.LookupError.IsZero() || snapMissing.Found {
		t.Fatalf("expected missing snapshot (LookupFailed=true, LookupError=zero), got %+v", snapMissing)
	}

	// 2. Server returns a WireSession whose encrypted metadata is tampered -> read failure with error reason, NOT missing.
	metaBytes, _ := proto.Marshal((&v1.Session{Id: "s-bad", Cwd: "/repo"}))
	badEnv := sealWireObj(t, machine, dom, s1, sec, nil, metaBytes, devicesec.SessionMeta, machine.id, "s-bad", "", 1)
	badEnv.Ciphertext[0] ^= 0xff // tamper ciphertext so opening fails

	opBad := fetchOp("s-bad")
	_, stepBad := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 60,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: opBad,
				ResponseBytes: testrelay.MarshalListSessionsResp([]*v1.RemoteSession{{
					SessionId: "s-bad",
					MachineId: machine.id,
					Meta:      badEnv,
				}}, nil),
			},
		}}},
	})
	pumpSecurityEffects(t, e, phone, nowMs+60, stepBad)

	snapBad := e.SessionSnapshot("s-bad")
	if !snapBad.LookupFailed || snapBad.Found || snapBad.LookupError.Kind != world.ReasonInvalidCiphertext {
		t.Fatalf("expected decrypt failure to report ReasonInvalidCiphertext (retryable, not missing), got found=%v failed=%v err=%+v",
			snapBad.Found, snapBad.LookupFailed, snapBad.LookupError)
	}

	// 3. Retrying FetchSessionAction clears the prior error and issues a fresh FetchSessionById RPC.
	opRetry := fetchOp("s-bad")
	if opRetry == 0 || opRetry == opBad {
		t.Fatalf("expected new retry FetchSessionById opID, got %d", opRetry)
	}
	snapRetrying := e.SessionSnapshot("s-bad")
	if !snapRetrying.LookingUp || snapRetrying.LookupFailed || !snapRetrying.LookupError.IsZero() {
		t.Fatalf("expected retrying snapshot to clear previous failure, got %+v", snapRetrying)
	}
}

func TestProjectPrefsRecoveryHistoryUnavailableAllowsRebuild(t *testing.T) {
	const nowMs int64 = 1_700_000_000_000
	dom := devicesec.Digest("sync-recovery-prefs", []byte{1})
	oldPhone := newSyncTestActor(t, 31)
	newPhone := newSyncTestActor(t, 32)
	recKey := newSyncTestActor(t, 33)
	newRecKey := newSyncTestActor(t, 34)
	account := oldPhone.id

	sec0 := bytes.Repeat([]byte{0x11}, 32)
	s0, s0Raw := buildSyncPQGenesis(t, account, dom, oldPhone, recKey, sec0, uint64(nowMs-2000))
	genHash, _ := s0.Hash()

	sec1 := bytes.Repeat([]byte{0x22}, 32)
	s1, s1Raw, stmtRaw := buildSyncPQRecovery(t, s0, recKey, newPhone, newRecKey, []devicesec.Member{newPhone.member(devicesec.Client)}, sec1, uint64(nowMs-1000), map[string]syncTestActor{newPhone.id: newPhone})
	leaseRaw := buildSyncPQLease(t, s1, newPhone, uint64(nowMs-500))

	e := NewEngine()
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{
			RandomBytes: bytes.Repeat([]byte{0x9c}, 256),
		}}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      account,
				DeviceId:     newPhone.id,
				InlineCrypto: false,
			},
		}}},
	})
	initRes := applyTestSecurityRecord(e, nowMs, security.RecordUpdate{
		NetworkGeneration: 1,
		Account:           account,
		Domain:            dom[:],
		Genesis:           genHash[:],
		States:            [][]byte{s0Raw, s1Raw},
		RecoveryProofs:    [][]byte{nil, stmtRaw},
		Lease:             leaseRaw,
		SelfMLKemPub:      newPhone.mlkemPub,
	})
	pumpSecurityEffects(t, e, newPhone, nowMs, initRes)
	e.secEngine.SetAuthToken("tok", nowMs+3*24*3600_000)
	_, startRes := e.HandleEvent(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}}})
	var legID uint64
	for _, ef := range startRes.Effects {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	e.HandleEvent(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID}}}}})

	// Pre-recovery ProjectPrefs sealed under epoch 1 (oldPhone's secret).
	oldPrefsRaw, err := proto.Marshal((&v1.ProjectPrefs{Schema: 1, Pinned: []*v1.ProjectPref{{Path: "/old"}}}))
	if err != nil {
		t.Fatal(err)
	}
	preRecEnv := sealWireObj(t, oldPhone, dom, s0, sec0, nil, oldPrefsRaw, devicesec.Prefs, "", "", ProjectPrefsObjectID, 3)

	// 1. Loading pre-recovery ProjectPrefs must NOT mark prefs Broken.
	loadStep := e.Run(func(ctx *StepContext) {
		e.openWireDirectoryBatchTag(ctx, nil, nil, nil, []*v1.AccountPrefsObject{
			{ObjectId: ProjectPrefsObjectID, Revision: 3, Envelope: preRecEnv},
		}, dirBatchMeta{kind: dirKindPrefsLoad})
	})
	pumpSecurityEffects(t, e, newPhone, nowMs+10, loadStep)
	if !e.prefs.Loaded || e.prefs.Broken || e.prefs.Revision != 3 || e.prefs.Prefs == nil {
		t.Fatalf("expected recovery-unavailable prefs to load cleanly as rebuildable empty prefs, got %+v", e.prefs)
	}

	// 2. Saving a new pref via CAS must succeed by rebuilding from empty at ExpectedRevision=3.
	casStep := e.Run(func(ctx *StepContext) {
		e.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: lists.PrefsOpPin, Path: "/proj/rebuilt"}, false, "/proj/rebuilt")
	})
	var getOp uint64
	for _, ef := range casStep.Effects {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
			getOp = rpc.OpId
		}
	}
	if getOp == 0 {
		t.Fatal("expected GET_ACCOUNT_PREFS RelayRpc for prefs CAS")
	}
	_, getRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 20,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          getOp,
				ResponseBytes: testrelay.MarshalGetPrefsResp(&v1.AccountPrefsObject{ObjectId: ProjectPrefsObjectID, Revision: 3, Envelope: preRecEnv}),
			},
		}}},
	})
	casEffs, _ := pumpSecurityEffects(t, e, newPhone, nowMs+20, getRes)
	var putReqBytes []byte
	for _, ef := range casEffs {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS {
			putReqBytes = rpc.RequestBytes
		}
	}
	var putReq v1.PutAccountPrefsRequest
	if len(putReqBytes) == 0 || proto.Unmarshal(putReqBytes, &putReq) != nil || putReq.ExpectedRevision != 3 || putReq.Envelope == nil {
		t.Fatalf("expected rebuilt PUT_ACCOUNT_PREFS RelayRpc at ExpectedRevision=3, got %+v", &putReq)
	}

	// 3. A genuinely corrupted ciphertext in the current epoch must still be rejected as Broken.
	badEnv := sealWireObj(t, newPhone, dom, s1, sec1, nil, oldPrefsRaw, devicesec.Prefs, "", "", ProjectPrefsObjectID, 4)
	badEnv.Ciphertext[0] ^= 0xff
	e.prefsQueue = nil
	badStep := e.Run(func(ctx *StepContext) {
		e.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: lists.PrefsOpPin, Path: "/proj/bad"}, false, "/proj/bad")
	})
	var badGetOp uint64
	for _, ef := range badStep.Effects {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
			badGetOp = rpc.OpId
		}
	}
	_, badGetRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 30,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          badGetOp,
				ResponseBytes: testrelay.MarshalGetPrefsResp(&v1.AccountPrefsObject{ObjectId: ProjectPrefsObjectID, Revision: 4, Envelope: badEnv}),
			},
		}}},
	})
	badEffs, _ := pumpSecurityEffects(t, e, newPhone, nowMs+30, badGetRes)
	for _, ef := range badEffs {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS {
			t.Fatal("tampered ProjectPrefs must not be overwritten by CAS")
		}
	}
	if e.w.PrefsGlobalError.Kind != world.ReasonInvalidCiphertext {
		t.Fatalf("expected verification error on tampered prefs, got %+v", e.w.PrefsGlobalError)
	}
}

func TestBuildAuthoritativeDevicesSeparatesTrustedAndRegistered(t *testing.T) {
	e := NewEngine()
	e.security.Loaded = true
	e.security.SelfDeviceID = "c-self"
	e.security.AuthorityDeviceID = "c-self"
	e.security.TrustedClients = map[string]bool{
		"c-self":        true,
		"c-unreg-phone": true,
	}
	e.security.TrustedMachines = map[string]bool{
		"m-reg":   true,
		"m-unreg": true,
	}

	opened := []decodedDevice{
		{DeviceID: "c-self", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, CreatedMs: 100, LastSeenMs: 200, Registered: true},
		{DeviceID: "m-reg", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE, CreatedMs: 100, LastSeenMs: 200, Registered: true},
	}
	auth := e.buildAuthoritativeDevices(opened)
	e.reconcileDecodedDevices(auth, nil, nil, true)

	sv := e.BuildSyncState(SyncStateOpts{IncludeDevices: true})
	byID := make(map[string]*world.SyncDevice, len(sv.Devices))
	for _, d := range sv.Devices {
		byID[d.DeviceID] = d
	}
	for _, id := range []string{"c-self", "m-reg"} {
		d := byID[id]
		if d == nil || !d.Trusted || !d.Registered {
			t.Fatalf("expected registered member %s to have Trusted=true, Registered=true, got %+v", id, d)
		}
	}
	for _, id := range []string{"c-unreg-phone", "m-unreg"} {
		d := byID[id]
		if d == nil || !d.Trusted || d.Registered {
			t.Fatalf("expected unregistered candidate %s to have Trusted=true, Registered=false, got %+v", id, d)
		}
	}
}

// TestDemoSeedThenSecurityConfigThenClearRejectsUnsignedEnvelope verifies review Must-Fix #2:
// seeding a demo world, configuring real security, and clearing local security (which resets
// secEngine.securityLocked) MUST NEVER reopen an unsigned-envelope bypass.
func TestDemoSeedThenSecurityConfigThenClearRejectsUnsignedEnvelope(t *testing.T) {
	nowMs := int64(1_791_078_000_000)
	phone := newSyncTestActor(t, 31)
	e := NewEngine()

	// 1. Seed a demo world before any security config.
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{{
					MachineId: "demo-m1",
					Online:    true,
					RawMeta:   mustMarshal((&v1.MachineMeta{Hostname: "DemoMac", ProtocolVersion: PeerVersion})),
				}},
			},
		}}},
	})
	if !e.demoMode {
		t.Fatalf("expected demoMode=true after SeedDemoWorld")
	}
	e.Run(func(ctx *StepContext) {
		e.DemoRenameDevice(ctx, "dev-demo", "Renamed")
		e.DemoRemoveDevice(ctx, "dev-removed")
		e.DemoDeleteMachineRecords(ctx, "demo-m1")
	})

	// 2. Configure real security (must clear demoMode and all demo mutation maps immediately).
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 10,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      phone.id,
				DeviceId:     phone.id,
				Server:       "https://relay.example.com",
				InlineCrypto: true,
				Foreground:   true,
			},
		}}},
	})
	if e.demoMode {
		t.Fatalf("expected SecurityConfigEvent to clear demoMode")
	}
	if len(e.demoRenamedDevices) != 0 || len(e.demoRemovedDevices) != 0 || len(e.demoDeletedMachines) != 0 {
		t.Fatalf("A-4⑥: expected clearDemoState to clear demo mutation maps, got renamed=%v removed=%v deleted=%v",
			e.demoRenamedDevices, e.demoRemovedDevices, e.demoDeletedMachines)
	}

	// 3. Clear local security (resets secEngine.securityLocked back to false).
	clearEffs := e.secEngine.RunWorkflow(nowMs+20, security.WorkflowRequest{ID: 99, Kind: security.WorkflowClearSecurity, EmitEffect: true}, e.securityDeviceOffers())
	for _, eff := range clearEffs {
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil {
			e.HandleEvent(&corev1.Event{
				NowMs: nowMs + 25,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
					SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: st.OpId},
				}}},
			})
		}
	}
	if e.demoMode {
		t.Fatalf("expected demoMode to stay false after ClearSecurity")
	}

	// 4. Feed an unsigned envelope through StreamRawFrame; it must NEVER be accepted as valid.
	e.running = true
	e.legID = 1
	unsignedFrame := testrelay.MarshalServerFrame(&v1.ServerFrame{
		Kind: &v1.ServerFrame_MachineUpdated{
			MachineUpdated: &v1.MachineUpdated{
				Machine: &v1.Machine{
					Id:     "evil-unsigned-m",
					Online: true,
					Meta:   &v1.Envelope{Ciphertext: mustMarshal((&v1.MachineMeta{Hostname: "EvilHost", ProtocolVersion: PeerVersion}))},
				},
			},
		},
	})
	_, res := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 30,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
			StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: 1, RawServerFrame: unsignedFrame},
		}}},
	})
	pumpSecurityEffects(t, e, phone, nowMs+30, res)
	if m := e.MachineEntry("evil-unsigned-m"); m != nil && (m.Meta != nil || !m.MetaBroken) {
		t.Fatalf("unsigned envelope MUST be rejected after SeedDemoWorld -> SecurityConfig -> ClearSecurity, got %+v", m)
	}
}

func TestProtocol18PrefsUnknownFieldPreservationCheckpointAndUnsupportedCommand(t *testing.T) {
	const nowMs int64 = 1_700_000_000_000
	phone := newSyncTestActor(t, 41)
	machine := newSyncTestActor(t, 42)
	rec := newSyncTestActor(t, 43)
	dom := devicesec.Digest("sync-proto18", []byte{1})
	sec := bytes.Repeat([]byte{0x5a}, 32)
	actors := map[string]syncTestActor{phone.id: phone, machine.id: machine}
	s0, s0Raw := buildSyncPQGenesis(t, phone.id, dom, phone, rec, sec, uint64(nowMs))
	gen, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, phone, []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}, nil, sec, sec, uint64(nowMs+10), actors)
	leaseRaw := buildSyncPQLease(t, s1, phone, uint64(nowMs+10))

	e := NewEngine()
	detEntropy := make([]byte, 4096)
	for off := 0; off < len(detEntropy); off += sha256.Size {
		var ctr [8]byte
		binary.LittleEndian.PutUint64(ctr[:], uint64(off/sha256.Size+1))
		sum := sha256.Sum256(ctr[:])
		copy(detEntropy[off:], sum[:])
	}
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 20,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy},
		}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 20,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      phone.id,
				DeviceId:     phone.id,
				InlineCrypto: false,
			},
		}}},
	})
	initRes := applyTestSecurityRecord(e, nowMs+20, security.RecordUpdate{
		NetworkGeneration: 1,
		Account:           phone.id,
		Domain:            dom[:],
		Genesis:           gen[:],
		States:            [][]byte{s0Raw, s1Raw},
		RecoveryProofs:    [][]byte{nil, nil},
		Lease:             leaseRaw,
		SelfMLKemPub:      phone.mlkemPub,
	})
	pumpSecurityEffects(t, e, phone, nowMs+20, initRes)
	e.secEngine.SetAuthToken("tok", nowMs+3*24*3600_000)
	e.relayEpoch = "epoch-proto18"
	_, startRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 20, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}}})
	var legID uint64
	for _, ef := range startRes.Effects {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	_, readyRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 21, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID}}}}})
	var machinesOp, sessionsOp, devicesOp uint64
	for _, ef := range readyRes.Effects {
		if r := ef.GetTransport().GetRelayRpc(); r != nil {
			switch r.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES:
				machinesOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS:
				sessionsOp = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				devicesOp = r.OpId
			}
		}
	}
	mmBootRaw := append(mustMarshal(&v1.MachineMeta{Hostname: "mac", ProtocolVersion: PeerVersion}), 0xb8, 0x3e, 0x01)
	dmBootRaw := append(mustMarshal(&v1.DeviceMeta{Name: "phone"}), 0xb8, 0x3e, 0x01)
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 22,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: machinesOp,
			ResponseBytes: testrelay.MarshalListMachinesResp([]*v1.Machine{{
				Id:     machine.id,
				Online: true,
				Meta:   sealWireObj(t, machine, dom, s1, sec, nil, mmBootRaw, devicesec.MachineMeta, machine.id, "", "", 1),
			}}),
		}}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 22,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          sessionsOp,
			ResponseBytes: testrelay.MarshalListSessionsResp(nil, nil),
		}}}},
	})
	_, bootListsRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 22,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: devicesOp,
			ResponseBytes: testrelay.MarshalListDevicesResp([]*v1.Device{{
				Id:   phone.id,
				Kind: v1.DeviceKind_DEVICE_KIND_CLIENT,
				Meta: sealWireObj(t, phone, dom, s1, sec, nil, dmBootRaw, devicesec.DeviceMeta, "", "", phone.id, 1),
			}}),
		}}}},
	})
	pumpSecurityEffects(t, e, phone, nowMs+22, bootListsRes)

	// 1. ProjectPrefs read-modify-write preserves unknown fields byte-for-byte across top-level, ProjectPref, ProjectSettings, and AgentSettings.
	topUnknown := []byte{0xfa, 0x3e, 0x05, 't', 'o', 'p', '-', 'u'}     // tag 999 bytes "top-u"
	pinUnknown := []byte{0xc2, 0x05, 0x05, 'p', 'i', 'n', '-', 'u'}     // tag 88 bytes "pin-u"
	projSetUnknown := []byte{0xca, 0x05, 0x05, 's', 'e', 't', '-', 'u'} // tag 89 bytes "set-u"
	agentUnknown := []byte{0xd2, 0x05, 0x05, 'a', 'g', 't', '-', 'u'}   // tag 90 bytes "agt-u"

	existingPin := &v1.ProjectPref{Path: "/proj/existing", SinceMs: 1000}
	existingPin.ProtoReflect().SetUnknown(pinUnknown)
	existingAgent := &v1.AgentSettings{Agent: v1.Agent_AGENT_CLAUDE, Model: "old-model"}
	existingAgent.ProtoReflect().SetUnknown(agentUnknown)
	existingSettings := &v1.ProjectSettings{
		Path:      "/proj/existing",
		MachineId: machine.id,
		Agent:     v1.Agent_AGENT_CLAUDE,
		Agents:    []*v1.AgentSettings{existingAgent},
	}
	existingSettings.ProtoReflect().SetUnknown(projSetUnknown)
	newerPrefs := &v1.ProjectPrefs{
		Schema:   1,
		Pinned:   []*v1.ProjectPref{existingPin},
		Settings: []*v1.ProjectSettings{existingSettings},
	}
	newerPrefs.ProtoReflect().SetUnknown(topUnknown)
	newerPrefsRaw, err := proto.Marshal(newerPrefs)
	if err != nil {
		t.Fatal(err)
	}
	newerPrefsEnv := sealWireObj(t, phone, dom, s1, sec, nil, newerPrefsRaw, devicesec.Prefs, "", "", ProjectPrefsObjectID, 5)

	// Enqueue both a new pin and an update to /proj/existing's CLAUDE AgentSettings.
	claude := v1.Agent_AGENT_CLAUDE
	casStep := e.Run(func(ctx *StepContext) {
		e.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: lists.PrefsOpPin, Path: "/proj/new"}, false, "/proj/new")
		e.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{
			Kind: lists.PrefsOpSetSettings,
			Path: "/proj/existing",
			SetSettings: &lists.PrefsSetSettingsOp{
				Path:  "/proj/existing",
				Agent: &claude,
				Sets:  []*v1.AgentSettings{{Agent: v1.Agent_AGENT_CLAUDE, Model: "new-model"}},
			},
		}, false, "/proj/existing")
	})
	var getOp uint64
	for _, ef := range casStep.Effects {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
			getOp = rpc.OpId
		}
	}
	if getOp == 0 {
		t.Fatal("expected GET_ACCOUNT_PREFS RelayRpc")
	}
	_, getRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 30,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          getOp,
				ResponseBytes: testrelay.MarshalGetPrefsResp(&v1.AccountPrefsObject{ObjectId: ProjectPrefsObjectID, Revision: 5, Envelope: newerPrefsEnv}),
			},
		}}},
	})
	casEffs, _ := pumpSecurityEffects(t, e, phone, nowMs+30, getRes)
	var putOp1 uint64
	var putReq1 v1.PutAccountPrefsRequest
	for _, ef := range casEffs {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS {
			putOp1 = rpc.OpId
			if err := proto.Unmarshal(rpc.RequestBytes, &putReq1); err != nil {
				t.Fatal(err)
			}
		}
	}
	if putReq1.Envelope == nil || putReq1.ExpectedRevision != 5 {
		t.Fatalf("expected first PUT_ACCOUNT_PREFS at ExpectedRevision=5, got %+v", &putReq1)
	}
	// Complete first PUT_ACCOUNT_PREFS (Revision 6) -> automatically starts second queued op (PrefsOpSetSettings).
	putResp1Bytes, _ := proto.Marshal(&v1.PutAccountPrefsResponse{
		Applied: true,
		Object:  &v1.AccountPrefsObject{ObjectId: ProjectPrefsObjectID, Revision: 6, Envelope: putReq1.Envelope},
	})
	_, putDone1 := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 32,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: putOp1, ResponseBytes: putResp1Bytes},
		}}},
	})
	nextEffs, _ := pumpSecurityEffects(t, e, phone, nowMs+32, putDone1)
	var getOp2 uint64
	for _, ef := range nextEffs {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
			getOp2 = rpc.OpId
		}
	}
	if getOp2 == 0 {
		t.Fatal("expected second GET_ACCOUNT_PREFS RelayRpc for PrefsOpSetSettings")
	}
	_, getRes2 := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 35,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          getOp2,
				ResponseBytes: testrelay.MarshalGetPrefsResp(&v1.AccountPrefsObject{ObjectId: ProjectPrefsObjectID, Revision: 6, Envelope: putReq1.Envelope}),
			},
		}}},
	})
	casEffs2, _ := pumpSecurityEffects(t, e, phone, nowMs+35, getRes2)
	var putReq v1.PutAccountPrefsRequest
	for _, ef := range casEffs2 {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS {
			if err := proto.Unmarshal(rpc.RequestBytes, &putReq); err != nil {
				t.Fatal(err)
			}
		}
	}
	if putReq.Envelope == nil || putReq.ExpectedRevision != 6 {
		t.Fatalf("expected second PUT_ACCOUNT_PREFS at ExpectedRevision=6, got %+v", &putReq)
	}
	var openedPrefs *v1.ProjectPrefs
	openStep := StepResult{Effects: e.secEngine.OpenBatch(nowMs+35, []security.OpenItem{{
		Env:             putReq.Envelope,
		ExpectedPurpose: devicesec.Prefs,
		RequestID:       ProjectPrefsObjectID,
		Seq:             7,
		History:         true,
	}}, func(res []security.OpenResult) {
		if len(res) != 1 || res[0].Err != nil {
			t.Fatalf("open re-sealed ProjectPrefs failed: %+v", res)
		}
		openedPrefs = res[0].Body.(*v1.ProjectPrefs)
	})}
	pumpSecurityEffects(t, e, phone, nowMs+35, openStep)
	if openedPrefs == nil {
		t.Fatal("re-sealed ProjectPrefs did not open")
	}
	if !bytes.Equal(openedPrefs.ProtoReflect().GetUnknown(), topUnknown) {
		t.Fatalf("top-level ProjectPrefs unknown bytes lost: got %x, want %x", openedPrefs.ProtoReflect().GetUnknown(), topUnknown)
	}
	if len(openedPrefs.Pinned) != 2 || !bytes.Equal(openedPrefs.Pinned[0].ProtoReflect().GetUnknown(), pinUnknown) {
		t.Fatalf("existing ProjectPref unknown bytes lost: got %+v", openedPrefs.Pinned)
	}
	if len(openedPrefs.Settings) != 1 || !bytes.Equal(openedPrefs.Settings[0].ProtoReflect().GetUnknown(), projSetUnknown) {
		t.Fatalf("ProjectSettings unknown bytes lost: got %+v", openedPrefs.Settings)
	}
	if len(openedPrefs.Settings[0].Agents) != 1 || openedPrefs.Settings[0].Agents[0].Model != "new-model" || !bytes.Equal(openedPrefs.Settings[0].Agents[0].ProtoReflect().GetUnknown(), agentUnknown) {
		t.Fatalf("AgentSettings model or unknown bytes mismatch: got %+v", openedPrefs.Settings[0].Agents)
	}

	// 2. validateSessionCheckpoint accepts unknown fields on LiveSnapshot while enforcing structural invariants.
	cpClean := &v1.LiveSnapshot{
		Session: &v1.Session{Id: "sess-cp", LastSeq: 3},
	}
	cpClean.ProtoReflect().SetUnknown([]byte{0xb8, 0x3e, 0x01})
	cpClean.Session.ProtoReflect().SetUnknown([]byte{0xb8, 0x3e, 0x02})
	cpRaw, err := proto.Marshal(cpClean)
	if err != nil {
		t.Fatal(err)
	}
	gotCP, bad := validateSessionCheckpoint("sess-cp", &v1.Session{Id: "sess-cp", LastSeq: 3, CurrentCheckpoint: cpRaw})
	if bad || gotCP == nil || gotCP.GetSession().GetLastSeq() != 3 || !devicesec.HasUnknownFields(gotCP) {
		t.Fatalf("expected LiveSnapshot with unknown fields to validate cleanly, got (%+v, bad=%v)", gotCP, bad)
	}
	if _, bad := validateSessionCheckpoint("sess-cp", &v1.Session{Id: "sess-cp", LastSeq: 2, CurrentCheckpoint: cpRaw}); !bad {
		t.Fatal("expected LiveSnapshot with LastSeq > meta.LastSeq to fail structural check")
	}
	if _, bad := validateSessionCheckpoint("other-sess", &v1.Session{Id: "other-sess", LastSeq: 3, CurrentCheckpoint: cpRaw}); !bad {
		t.Fatal("expected LiveSnapshot with mismatched Session.Id to fail structural check")
	}

	// 3. CommandResult{Outcome: "rejected", Reason: "unsupported_command"} settles as Rejected without freezing or retrying.
	var cmdReqID string
	cmdStep := e.Run(func(ctx *StepContext) {
		cmdReqID, _ = e.SubmitCommand(ctx, SubmitCommandParams{
			MachineID: machine.id,
			Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
		})
	})
	cmdEffs, _ := pumpSecurityEffects(t, e, phone, nowMs+50, cmdStep)
	var fwd *corev1.RelayRpcEffect
	for _, ef := range cmdEffs {
		if r := ef.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			fwd = r
		}
	}
	if fwd == nil {
		t.Fatalf("expected FORWARD RelayRpcEffect for %s", cmdReqID)
	}
	var fwdReq v1.ForwardRequest
	if err := proto.Unmarshal(fwd.RequestBytes, &fwdReq); err != nil {
		t.Fatal(err)
	}
	prep := e.inFlightCmds[cmdReqID]
	unsupRaw := mustMarshal(&v1.CommandResult{
		Outcome:         "rejected",
		Reason:          "unsupported_command",
		ErrorCode:       "unimplemented",
		ErrorMessage:    "this daemon does not know the command; update remote-agent",
		RequestKeyHash:  prep.RequestKeyHash,
		PayloadHash:     prep.PayloadHash,
		ResultAvailable: false,
	})
	unsupEnv := sealWireObj(t, machine, dom, s1, sec, nil, unsupRaw, devicesec.Result, machine.id, "", cmdReqID, 0)
	_, unsupOut := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 60,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          fwd.OpId,
				ResponseBytes: testrelay.MarshalForwardResp(fwdReq.AttemptId, "rejected", "unsupported_command", unsupEnv),
			},
		}}},
	})
	unsupEffs, settled := pumpSecurityEffects(t, e, phone, nowMs+60, unsupOut)
	if len(settled) != 1 || settled[0].Category != outcome.Rejected || settled[0].ErrorCode != "unimplemented" || settled[0].ErrorReason.Kind != world.ReasonDaemonOutOfDate || settled[0].Frozen {
		t.Fatalf("expected unsupported_command to settle as Rejected/ReasonDaemonOutOfDate without freezing, got %+v", settled)
	}
	for _, ef := range unsupEffs {
		if r := ef.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			t.Fatal("unsupported_command must not trigger automatic retry")
		}
	}
	if _, stillInFlight := e.inFlightCmds[cmdReqID]; stillInFlight {
		t.Fatal("unsupported_command left command in-flight")
	}
}

// Regression guard (#5): ensures an AccountPrefsObject written by a client before its removal
// remains decryptable via the PrevSecret chain by current members and merges cleanly during CAS,
// while rejecting envelopes signed by the removed client after the removal epoch.
func TestAccountPrefsFromRemovedWriterSurvivesEpochAndCASMerges(t *testing.T) {
	const nowMs int64 = 1_700_000_000_000
	dom := devicesec.Digest("sync-removed-writer-prefs", []byte{1})
	authority := newSyncTestActor(t, 51)
	writer := newSyncTestActor(t, 52)
	reader := newSyncTestActor(t, 53)
	recKey := newSyncTestActor(t, 54)
	account := authority.id

	// s0 (epoch 1): authority only.
	actors := map[string]syncTestActor{authority.id: authority, writer.id: writer, reader.id: reader}
	sec0 := bytes.Repeat([]byte{0x11}, 32)
	s0, s0Raw := buildSyncPQGenesis(t, account, dom, authority, recKey, sec0, uint64(nowMs-3000))
	genHash, _ := s0.Hash()

	// s1 (epoch 2): add writer, carrying PrevSecret from sec0 -> sec1.
	sec1 := bytes.Repeat([]byte{0x22}, 32)
	s1, s1Raw := buildSyncPQNextState(t, s0, authority, []devicesec.Member{authority.member(devicesec.Client), writer.member(devicesec.Client)}, nil, sec0, sec1, uint64(nowMs-2500), actors)

	// s2 (epoch 3): add reader, carrying PrevSecret from sec1 -> sec2.
	sec2 := bytes.Repeat([]byte{0x33}, 32)
	s2, s2Raw := buildSyncPQNextState(t, s1, authority, []devicesec.Member{authority.member(devicesec.Client), writer.member(devicesec.Client), reader.member(devicesec.Client)}, nil, sec1, sec2, uint64(nowMs-2000), actors)

	// Writer seals rev 1 AccountPrefsObject under epoch 2 (s1/sec1, 2 PrevSecret hops behind head) pinning "/stored".
	writerPrefsRaw, err := proto.Marshal(&v1.ProjectPrefs{
		Schema: 1,
		Pinned: []*v1.ProjectPref{{Path: "/stored"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writerPrefsEnv := sealWireObj(t, writer, dom, s1, sec1, nil, writerPrefsRaw, devicesec.Prefs, "", "", ProjectPrefsObjectID, 1)

	// s3 (epoch 4): remove writer, carrying PrevSecret continuity from sec2 -> sec3.
	sec3 := bytes.Repeat([]byte{0x44}, 32)
	s3, s3Raw := buildSyncPQNextState(t, s2, authority, []devicesec.Member{authority.member(devicesec.Client), reader.member(devicesec.Client)}, []string{writer.id}, sec2, sec3, uint64(nowMs-1000), actors)
	leaseRaw := buildSyncPQLease(t, s3, authority, uint64(nowMs-500))

	// Boot reader's sync.Engine on the post-removal chain [s0, s1, s2, s3] + lease.
	e := NewEngine()
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{
			RandomBytes: bytes.Repeat([]byte{0x5e}, 256),
		}}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      account,
				DeviceId:     reader.id,
				InlineCrypto: false,
			},
		}}},
	})
	initRes := applyTestSecurityRecord(e, nowMs, security.RecordUpdate{
		NetworkGeneration: 1,
		Account:           account,
		Domain:            dom[:],
		Genesis:           genHash[:],
		States:            [][]byte{s0Raw, s1Raw, s2Raw, s3Raw},
		Lease:             leaseRaw,
		SelfMLKemPub:      reader.mlkemPub,
	})
	pumpSecurityEffects(t, e, reader, nowMs, initRes)
	e.secEngine.SetAuthToken("tok-reader", nowMs+3*24*3600_000)

	ids, fs := seedEntropy(12)
	_, startRes := e.HandleEvent(&corev1.Event{
		NowMs:      nowMs,
		MonoMs:     1_000,
		RandomIds:  ids,
		UnitFloats: fs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var legID uint64
	for _, ef := range startRes.Effects {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	if legID == 0 {
		t.Fatal("expected OpenStreamEffect on reader START")
	}
	_, readyRes := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: 1_010,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs + 10},
		}}},
	})
	initGet := testrelay.FindRelayRpc(readyRes.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS)
	if initGet == nil {
		t.Fatal("expected initial GET_ACCOUNT_PREFS on StreamReady")
	}

	// 1. Initial load: reader decrypts writer's pre-removal epoch-2 prefs via PrevSecret chain.
	storedObj := &v1.AccountPrefsObject{ObjectId: ProjectPrefsObjectID, Revision: 1, Envelope: writerPrefsEnv}
	_, loadRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 20,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          initGet.OpId,
				ResponseBytes: testrelay.MarshalGetPrefsResp(storedObj),
			},
		}}},
	})
	pumpSecurityEffects(t, e, reader, nowMs+20, loadRes)
	if !e.prefs.Loaded || e.prefs.Broken || e.prefs.Revision != 1 || e.prefs.Prefs == nil {
		t.Fatalf("expected removed writer's epoch-2 prefs to load cleanly, got %+v", e.prefs)
	}
	if !slices.ContainsFunc(e.prefs.Prefs.Pinned, func(p *v1.ProjectPref) bool { return p.Path == "/stored" }) {
		t.Fatalf("expected /stored pinned after initial load, got %+v", e.prefs.Prefs)
	}

	// 2. CAS write: reader hides "/next", merges onto writer's rev 1, and seals rev 2 under epoch 3.
	casStep := e.Run(func(ctx *StepContext) {
		e.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: lists.PrefsOpHide, Path: "/next"}, false, "/next")
	})
	casGet := testrelay.FindRelayRpc(casStep.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS)
	if casGet == nil {
		t.Fatal("expected GET_ACCOUNT_PREFS for CAS merge")
	}
	_, casGetRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 30,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          casGet.OpId,
				ResponseBytes: testrelay.MarshalGetPrefsResp(storedObj),
			},
		}}},
	})
	casEffs, _ := pumpSecurityEffects(t, e, reader, nowMs+30, casGetRes)
	putRpc := testrelay.FindRelayRpc(casEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS)
	if putRpc == nil {
		t.Fatalf("expected PUT_ACCOUNT_PREFS after opening removed writer's prefs, got effects=%+v", casEffs)
	}
	var putReq v1.PutAccountPrefsRequest
	if err := proto.Unmarshal(putRpc.RequestBytes, &putReq); err != nil {
		t.Fatal(err)
	}
	if putReq.ExpectedRevision != 1 || putReq.Envelope == nil {
		t.Fatalf("expected ExpectedRevision=1 and sealed envelope, got rev=%d env=%v", putReq.ExpectedRevision, putReq.Envelope != nil)
	}
	hdr, err := devicesec.ParseHeader(putReq.Envelope.SecurityHeader)
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Sender != reader.id || hdr.Epoch != s3.Core.Epoch || hdr.ContentEpoch != s3.Core.ContentEpoch || hdr.Seq != 2 {
		t.Fatalf("expected merged prefs sealed by reader at epoch %d contentEpoch %d seq 2, got sender=%q epoch=%d contentEpoch=%d seq=%d",
			s3.Core.Epoch, s3.Core.ContentEpoch, hdr.Sender, hdr.Epoch, hdr.ContentEpoch, hdr.Seq)
	}

	mergedObj := &v1.AccountPrefsObject{ObjectId: ProjectPrefsObjectID, Revision: 2, Envelope: putReq.Envelope}
	_, putRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 40,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          putRpc.OpId,
				ResponseBytes: testrelay.MarshalPutPrefsResp(true, mergedObj),
			},
		}}},
	})
	pumpSecurityEffects(t, e, reader, nowMs+40, putRes)
	if e.prefs.Broken || e.prefs.Revision != 2 || !e.w.PrefsGlobalError.IsZero() {
		t.Fatalf("expected clean rev 2 after CAS merge, got prefs=%+v err=%+v", e.prefs, e.w.PrefsGlobalError)
	}
	if !slices.ContainsFunc(e.prefs.Prefs.Pinned, func(p *v1.ProjectPref) bool { return p.Path == "/stored" }) ||
		!slices.ContainsFunc(e.prefs.Prefs.Hidden, func(p *v1.ProjectPref) bool { return p.Path == "/next" }) {
		t.Fatalf("expected both /stored pinned and /next hidden after CAS merge, got %+v", e.prefs.Prefs)
	}

	// 3. Negative guard: an envelope signed by the already-removed writer at post-removal epoch 4 must be rejected.
	forgedEnv := sealWireObj(t, writer, dom, s3, sec3, nil, writerPrefsRaw, devicesec.Prefs, "", "", ProjectPrefsObjectID, 3)
	forgedStep := e.Run(func(ctx *StepContext) {
		e.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: lists.PrefsOpPin, Path: "/after-forged"}, false, "/after-forged")
	})
	forgedGet := testrelay.FindRelayRpc(forgedStep.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS)
	_, forgedGetRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 50,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          forgedGet.OpId,
				ResponseBytes: testrelay.MarshalGetPrefsResp(&v1.AccountPrefsObject{ObjectId: ProjectPrefsObjectID, Revision: 3, Envelope: forgedEnv}),
			},
		}}},
	})
	forgedEffs, _ := pumpSecurityEffects(t, e, reader, nowMs+50, forgedGetRes)
	if testrelay.FindRelayRpc(forgedEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS) != nil {
		t.Fatal("prefs signed by removed client at post-removal epoch must not be accepted or overwritten")
	}
	if e.w.PrefsGlobalError.Kind != world.ReasonInvalidCiphertext {
		t.Fatalf("expected ReasonInvalidCiphertext for post-removal writer prefs, got %+v", e.w.PrefsGlobalError)
	}
}

func TestFailedSyncStatesTouchDoesNotRefreshTransportFreshness(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	phone := newSyncTestActor(t, 1)
	machine := newSyncTestActor(t, 2)
	rec := newSyncTestActor(t, 3)
	dom := devicesec.Digest("sync-touch-freshness-domain", []byte{7})
	sec := bytes.Repeat([]byte{0x77}, 32)
	actors := map[string]syncTestActor{phone.id: phone, machine.id: machine}
	s0, s0Raw := buildSyncPQGenesis(t, phone.id, dom, phone, rec, sec, uint64(nowMs))
	gen, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, phone, []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}, nil, sec, sec, uint64(nowMs+10), actors)
	leaseRaw := buildSyncPQLease(t, s1, phone, uint64(nowMs+10))

	e := NewEngine()
	detEntropy := make([]byte, 2048)
	for off := range detEntropy {
		detEntropy[off] = byte(off*13 + 5)
	}
	e.HandleEvent(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy}}}}})

	// Keep an in-memory CAS store so syncStageTouch exercises the real READ -> BATCH_WRITE path.
	initRec := &security.PersistedRecord{
		Pin:               devicesec.Pin{Account: phone.id, Domain: dom, Genesis: gen},
		MemberID:          phone.id,
		Member:            true,
		Server:            "https://relay.example.com",
		States:            [][]byte{s0Raw, s1Raw},
		Lease:             leaseRaw,
		FloorMs:           nowMs,
		DeviceMLKemPub:    slices.Clone(phone.mlkemPub),
		AuthorityMLDSAPub: slices.Clone(phone.mldsaPub),
	}
	storedRec, err := initRec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	storedRev := "rev-1"
	bootstrapTestSecurityRecord(t, e, phone, nowMs, initRec, "tok-touch")

	pumpWithCAS := func(ts int64, initRes StepResult) (rpcOp uint64, sawDirectOffer bool) {
		queue := slices.Clone(initRes.Effects)
		for len(queue) > 0 {
			ef := queue[0]
			queue = queue[1:]
			if sr := ef.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
				rpcOp = sr.OpId
			}
			if ef.GetTransport().GetDirectSignalSend() != nil {
				sawDirectOffer = true
			}
			if st := ef.GetSecurity().GetSecurityStorage(); st != nil {
				var resEv *corev1.SecurityStorageResultEvent
				switch st.Op {
				case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ:
					resEv = &corev1.SecurityStorageResultEvent{OpId: st.OpId, Found: true, Revision: storedRev, Data: slices.Clone(storedRec)}
				case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_BATCH_COMMIT:
					for _, w := range st.Batch {
						if w.Bucket == corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD && w.Key == "record" && !w.Remove {
							storedRec = slices.Clone(w.Data)
							storedRev = w.NextRevision
						}
					}
					resEv = &corev1.SecurityStorageResultEvent{OpId: st.OpId, Found: true, Revision: storedRev}
				}
				if resEv != nil {
					_, stepRes := e.HandleEvent(&corev1.Event{
						NowMs:  ts,
						MonoMs: ts - nowMs,
						Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: resEv}}},
					})
					queue = append(queue, stepRes.Effects...)
				}
			}
			if ag := ef.GetSecurity().GetSecurityKeyAgree(); ag != nil {
				peer, err := ecdh.X25519().NewPublicKey(ag.PeerPublic)
				if err != nil {
					t.Fatal(err)
				}
				shared, err := phone.x.ECDH(peer)
				if err != nil {
					t.Fatal(err)
				}
				_, stepRes := e.HandleEvent(&corev1.Event{
					NowMs:  ts,
					MonoMs: ts - nowMs,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{
						SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: ag.OpId, Shared: shared},
					}}},
				})
				queue = append(queue, stepRes.Effects...)
			}
		}
		return rpcOp, sawDirectOffer
	}

	e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 5,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{
				Supported:       true,
				Account:         phone.id,
				ProtocolVersion: PeerVersion,
				ServerHost:      "127.0.0.1",
				PlatformAgent:   "TestAndroid/1.0",
			},
		}}},
	})
	e.secEngine.SetAuthToken("tok-touch", nowMs+3*24*3600_000)
	_, startRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 10, MonoMs: 10, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}}})
	var legID uint64
	for _, ef := range startRes.Effects {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	initOp, _ := pumpWithCAS(nowMs+10, startRes)
	if initOp == 0 {
		t.Fatal("expected initial GET_SECURITY_STATES after START")
	}
	respBytes, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: 2})
	_, okRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 15, MonoMs: 15,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: initOp, ResponseBytes: respBytes},
		}}},
	})
	pumpWithCAS(nowMs+15, okRes)
	_, streamRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 20, MonoMs: 20, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID}}}}})
	pumpWithCAS(nowMs+20, streamRes)

	ciBefore, ok := e.secEngine.CoordInfo()
	if !ok || ciBefore.StartedAt != nowMs+10 {
		t.Fatalf("expected initial verified StartedAt=%d, got %+v ok=%v", nowMs+10, ciBefore, ok)
	}

	// Advance past FreshMs (20s): DIRECT_ENGINE tick triggers CoordAuthorize -> SyncStatesTag(touch=true).
	// Because FloorMs < nowMs+25_000, syncStageTouch writes FloorMs BEFORE GET_SECURITY_STATES.
	// That local touch MUST NOT bump StartedAt or start a direct round while the RPC is still pending or fails.
	tTouch := nowMs + 25_000
	_, tickRes := e.HandleEvent(&corev1.Event{
		NowMs: tTouch, MonoMs: 25_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: e.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE}].id,
				Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE,
			},
		}}},
	})
	rpcOp1, directStartedOnTouch := pumpWithCAS(tTouch, tickRes)
	if rpcOp1 == 0 {
		t.Fatal("expected GET_SECURITY_STATES after syncStageTouch")
	}
	if directStartedOnTouch {
		t.Fatal("local syncStageTouch must not refresh direct freshness before GetSecurityStates succeeds")
	}
	if ciMid, _ := e.secEngine.CoordInfo(); ciMid.StartedAt != ciBefore.StartedAt {
		t.Fatalf("syncStageTouch prematurely bumped verified StartedAt from %d to %d", ciBefore.StartedAt, ciMid.StartedAt)
	}

	// Fail GetSecurityStates with timeout: RecoveryStatusStale must surface immediately and StartedAt stay stale.
	_, errRes := e.HandleEvent(&corev1.Event{
		NowMs: tTouch + 5_000, MonoMs: 30_000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               rpcOp1,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT,
				DiagnosticMessage:  "timeout",
			},
		}}},
	})
	pumpWithCAS(tTouch+5_000, errRes)
	if !e.security.RecoveryStatusStale {
		t.Fatal("expected RecoveryStatusStale=true immediately after GetSecurityStates timeout")
	}
	if ciFail, _ := e.secEngine.CoordInfo(); ciFail.StartedAt != ciBefore.StartedAt {
		t.Fatalf("failed GetSecurityStates must keep stale StartedAt=%d, got %d", ciBefore.StartedAt, ciFail.StartedAt)
	}

	// Next tick succeeds: RecoveryStatusStale clears and StartedAt advances to the successful sync's start time.
	tRecover := nowMs + 40_000
	_, tick2 := e.HandleEvent(&corev1.Event{
		NowMs: tRecover, MonoMs: 40_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: e.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE}].id,
				Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE,
			},
		}}},
	})
	rpcOp2, _ := pumpWithCAS(tRecover, tick2)
	if rpcOp2 == 0 || rpcOp2 == rpcOp1 {
		t.Fatalf("expected fresh GET_SECURITY_STATES retry, got op=%d", rpcOp2)
	}
	_, recRes := e.HandleEvent(&corev1.Event{
		NowMs: tRecover + 100, MonoMs: 40_100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: rpcOp2, ResponseBytes: respBytes},
		}}},
	})
	pumpWithCAS(tRecover+100, recRes)
	if e.security.RecoveryStatusStale {
		t.Fatal("expected RecoveryStatusStale=false after GetSecurityStates succeeds")
	}
	if ciOk, _ := e.secEngine.CoordInfo(); ciOk.StartedAt != tRecover {
		t.Fatalf("expected StartedAt=%d after successful GetSecurityStates, got %d", tRecover, ciOk.StartedAt)
	}
}

func TestAuthorizeDropPathsAndHungSyncRecovery(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	phone := newSyncTestActor(t, 11)
	machine := newSyncTestActor(t, 12)
	rec := newSyncTestActor(t, 13)
	dom := devicesec.Digest("authorize-drop-paths", []byte{7})
	sec := bytes.Repeat([]byte{0x5d}, 32)
	actors := map[string]syncTestActor{phone.id: phone, machine.id: machine}
	s0, s0Raw := buildSyncPQGenesis(t, phone.id, dom, phone, rec, sec, uint64(nowMs))
	gen, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, phone, []devicesec.Member{phone.member(devicesec.Client), machine.member(devicesec.Machine)}, nil, sec, sec, uint64(nowMs+10), actors)
	leaseRaw := buildSyncPQLease(t, s1, phone, uint64(nowMs+10))

	detEntropy := make([]byte, 2048)
	for off := range detEntropy {
		detEntropy[off] = byte(off*29 + 5)
	}

	// Path 1: requestSyncSecurity before security bootstrap (and when secEngine == nil)
	// must report AuthorizeDone(false) so the transport gate does not stay stuck.
	t.Run("unbootstrapped_and_nil_sec_engine", func(t *testing.T) {
		e := NewEngine()
		e.HandleEvent(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy}}}}})
		e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 1,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
				TransportConfig: &corev1.TransportConfigEvent{Supported: true, Account: phone.id, ProtocolVersion: PeerVersion, ServerHost: "127.0.0.1"},
			}}},
		})
		c := e.ensureTransportCoord()
		e.Run(func(ctx *StepContext) {
			e.emitCoordEffects(ctx, c.SetLifecycle(nowMs+2, true))
			e.emitCoordEffects(ctx, c.SetMainLeg(nowMs+2, true))
		})
		// Unbootstrapped secEngine returned early; OnAuthorizeDone(false) must have cleared the gate,
		// so a tick after AuthorizeNearGapMs retries once security bootstraps.
		bootstrapTestSecurityRecord(t, e, phone, nowMs+3, &security.PersistedRecord{
			Pin:      devicesec.Pin{Account: phone.id, Domain: dom, Genesis: gen},
			MemberID: phone.id,
			Member:   true,
			Server:   "https://relay.example.com",
			States:   [][]byte{s0Raw, s1Raw},
			Lease:    leaseRaw,
			FloorMs:  nowMs + 60_000,
		}, "tok-boot")
		e.secEngine.SetAuthToken("tok-boot", nowMs+3*24*3600_000)

		// Advance past FreshMs so a tick requests CoordAuthorize again.
		tRetry := nowMs + 25_000
		res := e.Run(func(ctx *StepContext) {
			e.nowMs = tRetry
			e.emitCoordEffects(ctx, c.OnEngineTimer(tRetry))
		})
		var gotRPC bool
		for _, ef := range res.Effects {
			if sr := ef.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
				gotRPC = true
			}
		}
		if !gotRPC {
			t.Fatal("expected CoordAuthorize after unbootstrapped skip to remain unlocked and emit GET_SECURITY_STATES")
		}

		// Also verify nil secEngine does not panic and clears the gate.
		eNil := NewEngine()
		eNil.secEngine = nil
		eNil.nowMs = nowMs + 10
		eNil.Run(func(ctx *StepContext) {
			if eNil.requestSyncSecurity(ctx, true) {
				t.Fatal("expected requestSyncSecurity with nil secEngine to return false")
			}
			eNil.emitCoordEffects(ctx, []transport.CoordEffect{transport.CoordAuthorize{}})
		})
	})

	// Path 2: OnSyncStatesDone arriving while activeStepCtx == nil must defer into the
	// next step instead of dropping AuthorizeDone.
	t.Run("deferred_when_active_step_ctx_nil", func(t *testing.T) {
		e := NewEngine()
		e.HandleEvent(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy}}}}})
		bootstrapTestSecurityRecord(t, e, phone, nowMs, &security.PersistedRecord{
			Pin:      devicesec.Pin{Account: phone.id, Domain: dom, Genesis: gen},
			MemberID: phone.id,
			Member:   true,
			Server:   "https://relay.example.com",
			States:   [][]byte{s0Raw, s1Raw},
			Lease:    leaseRaw,
			FloorMs:  nowMs + 60_000,
		}, "tok-defer")
		e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 5,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
				TransportConfig: &corev1.TransportConfigEvent{Supported: true, Account: phone.id, ProtocolVersion: PeerVersion, ServerHost: "127.0.0.1"},
			}}},
		})
		e.secEngine.SetAuthToken("tok-defer", nowMs+3*24*3600_000)
		c := e.ensureTransportCoord()
		e.Run(func(ctx *StepContext) {
			e.emitCoordEffects(ctx, c.SetLifecycle(nowMs+10, true))
			e.emitCoordEffects(ctx, c.SetMainLeg(nowMs+10, true))
		})
		// Trigger CoordAuthorize past FreshMs to set transport authorizing=true and emit GET_SECURITY_STATES.
		t1 := nowMs + 25_000
		res1 := e.Run(func(ctx *StepContext) {
			e.nowMs = t1
			e.emitCoordEffects(ctx, c.OnEngineTimer(t1))
		})
		var rpcOp1 uint64
		for _, ef := range res1.Effects {
			if sr := ef.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
				rpcOp1 = sr.OpId
			}
		}
		if rpcOp1 == 0 || e.activeSecOpID == 0 {
			t.Fatalf("expected GET_SECURITY_STATES and activeSecOpID after CoordAuthorize, got rpcOp=%d activeSecOpID=%d", rpcOp1, e.activeSecOpID)
		}
		// Deliver the RPC failure directly to secEngine while activeStepCtx == nil so OnSyncStatesDone
		// runs outside any active step.
		if e.activeStepCtx != nil {
			t.Fatal("expected activeStepCtx == nil outside step")
		}
		_ = e.secEngine.HandleRelayRpcResult(t1+100, &corev1.RelayRpcResultEvent{
			OpId:               rpcOp1,
			TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
			DiagnosticMessage:  "offline",
		})
		if len(e.pendingSyncDone) != 1 {
			t.Fatalf("expected deferred completion queued, got %d", len(e.pendingSyncDone))
		}
		// Next step flushes pendingSyncDone, clears activeSecOpID, and releases authorizing gate.
		// Advance past AuthorizeNearGapMs (2s) but well below AuthorizeTimeoutMs (15s) to prove
		// the flush itself released the gate (not the 15s timeout fallback).
		t2 := t1 + transport.AuthorizeNearGapMs
		res := e.Run(func(ctx *StepContext) {
			e.nowMs = t2
			e.emitCoordEffects(ctx, c.OnEngineTimer(t2))
		})
		if e.activeSecOpID == 0 {
			t.Fatal("expected next tick after deferred flush to issue a fresh sync")
		}
		if len(e.pendingSyncDone) != 0 {
			t.Fatalf("expected pendingSyncDone drained, got %d", len(e.pendingSyncDone))
		}
		var rpcOp2 uint64
		for _, ef := range res.Effects {
			if sr := ef.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
				rpcOp2 = sr.OpId
			}
		}
		if rpcOp2 == 0 || rpcOp2 == rpcOp1 {
			t.Fatalf("expected flushed OnSyncStatesDone to unlock authorizing gate within 2s (before 15s timeout), got rpcOp2=%d", rpcOp2)
		}
	})

	// Path 3: OnSyncStatesDone(tag, nil) when CoordInfo() is false and neither Removed nor
	// Cleared must still report OnAuthorizeDone(false).
	t.Run("sync_ok_without_coord_info_or_removed", func(t *testing.T) {
		e := NewEngine()
		e.HandleEvent(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy}}}}})
		e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 5,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
				TransportConfig: &corev1.TransportConfigEvent{Supported: true, Account: phone.id, ProtocolVersion: PeerVersion, ServerHost: "127.0.0.1"},
			}}},
		})
		// Leave secEngine uninitialized: CoordInfo() == false, Removed == false, Cleared == false.
		if _, ok := e.secEngine.CoordInfo(); ok {
			t.Fatal("expected CoordInfo() == false on uninitialized secEngine")
		}
		snap := e.secEngine.Snapshot()
		if snap.Removed || snap.Cleared {
			t.Fatalf("expected Removed=false Cleared=false, got %+v", snap)
		}
		c := e.ensureTransportCoord()
		e.Run(func(ctx *StepContext) {
			// Put transport into authorizing=true directly via SetLifecycle+SetMainLeg (without going through emitCoordEffects).
			_ = c.SetLifecycle(nowMs+10, true)
			effs := c.SetMainLeg(nowMs+10, true)
			var sawAuth bool
			for _, ef := range effs {
				if _, ok := ef.(transport.CoordAuthorize); ok {
					sawAuth = true
				}
			}
			if !sawAuth {
				t.Fatal("expected CoordAuthorize")
			}
			e.activeSecOpID = e.allocOpID()
			tag := e.allocSecOp(&pendingSecOp{kind: secOpSyncStates, opID: e.activeSecOpID})
			e.nowMs = nowMs + 11
			e.OnSyncStatesDone(tag, nil)
		})
		// Verify authorizing gate is now open (can re-authorize after AuthorizeNearGapMs, well before 15s).
		t2 := nowMs + 10 + transport.AuthorizeNearGapMs
		effs := c.OnEngineTimer(t2)
		var sawRetry bool
		for _, ef := range effs {
			if _, ok := ef.(transport.CoordAuthorize); ok {
				sawRetry = true
			}
		}
		if !sawRetry {
			t.Fatal("expected OnSyncStatesDone(nil) with !CoordInfo && !Removed && !Cleared to release authorizing gate")
		}
	})

	// Path 4: Hung GET_SECURITY_STATES RPC (never answered) must recover after AuthorizeTimeoutMs
	// and allow a subsequent sync to succeed and resume discovery.
	t.Run("hung_sync_rpc_recovers_after_timeout", func(t *testing.T) {
		e := NewEngine()
		e.HandleEvent(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: detEntropy}}}}})
		bootstrapTestSecurityRecord(t, e, phone, nowMs, &security.PersistedRecord{
			Pin:      devicesec.Pin{Account: phone.id, Domain: dom, Genesis: gen},
			MemberID: phone.id,
			Member:   true,
			Server:   "https://relay.example.com",
			States:   [][]byte{s0Raw, s1Raw},
			Lease:    leaseRaw,
			FloorMs:  nowMs + 120_000,
		}, "tok-hung")
		e.HandleEvent(&corev1.Event{
			NowMs: nowMs + 5,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
				TransportConfig: &corev1.TransportConfigEvent{Supported: true, Account: phone.id, ProtocolVersion: PeerVersion, ServerHost: "127.0.0.1"},
			}}},
		})
		e.secEngine.SetAuthToken("tok-hung", nowMs+3*24*3600_000)
		_, startRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 10, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}}})
		_, fgRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 10, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND}}}}})
		var legID, initOp uint64
		for _, effs := range [][]*corev1.Effect{startRes.Effects, fgRes.Effects} {
			for _, ef := range effs {
				if os := ef.GetTransport().GetOpenStream(); os != nil {
					legID = os.LegId
				}
				if sr := ef.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
					initOp = sr.OpId
				}
			}
		}
		respBytes, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: 2})
		if initOp != 0 {
			_, r := e.HandleEvent(&corev1.Event{
				NowMs: nowMs + 15, MonoMs: 15,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
					RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: initOp, ResponseBytes: respBytes},
				}}},
			})
			pumpSecurityEffects(t, e, phone, nowMs+15, r)
		}
		_, streamRes := e.HandleEvent(&corev1.Event{NowMs: nowMs + 20, MonoMs: 20, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID}}}}})
		pumpSecurityEffects(t, e, phone, nowMs+20, streamRes)

		fireDirectTick := func(at int64) StepResult {
			_, res := e.HandleEvent(&corev1.Event{
				NowMs: at, MonoMs: at - nowMs,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
					TimerFired: &corev1.TimerFiredEvent{
						TimerId: e.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE}].id,
						Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_ENGINE,
					},
				}}},
			})
			return res
		}
		findSyncRPC := func(effs []*corev1.Effect) uint64 {
			for _, ef := range effs {
				if sr := ef.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
					return sr.OpId
				}
			}
			return 0
		}

		// Expire FreshMs so tick issues GET_SECURITY_STATES (rpcOp1), then drop its response forever.
		t1 := nowMs + 25_000
		rpcOp1 := findSyncRPC(fireDirectTick(t1).Effects)
		if rpcOp1 == 0 {
			t.Fatal("expected first GET_SECURITY_STATES RPC")
		}
		// Before AuthorizeTimeoutMs, ticks must not re-issue GET_SECURITY_STATES.
		for _, delta := range []int64{5_000, 10_000, 14_000} {
			if op := findSyncRPC(fireDirectTick(t1 + delta).Effects); op != 0 {
				t.Fatalf("unexpected duplicate GET_SECURITY_STATES at +%dms before timeout: op=%d", delta, op)
			}
		}
		// At AuthorizeTimeoutMs (15s), both transport.Engine and security.Engine recover and emit a fresh RPC.
		t2 := t1 + transport.AuthorizeTimeoutMs
		rpcOp2 := findSyncRPC(fireDirectTick(t2).Effects)
		if rpcOp2 == 0 || rpcOp2 == rpcOp1 {
			t.Fatalf("expected fresh GET_SECURITY_STATES after timeout, got rpcOp2=%d (rpcOp1=%d)", rpcOp2, rpcOp1)
		}
		// A late failure on the superseded rpcOp1 must NOT clobber rpcOp2.
		_, lateErr := e.HandleEvent(&corev1.Event{
			NowMs: t2 + 100, MonoMs: t2 + 100 - nowMs,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:               rpcOp1,
					TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT,
					DiagnosticMessage:  "late stale error",
				},
			}}},
		})
		pumpSecurityEffects(t, e, phone, t2+100, lateErr)

		// Completing rpcOp2 refreshes security proof and resumes direct discovery.
		_, okRes := e.HandleEvent(&corev1.Event{
			NowMs: t2 + 200, MonoMs: t2 + 200 - nowMs,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: rpcOp2, ResponseBytes: respBytes},
			}}},
		})
		pumpSecurityEffects(t, e, phone, t2+200, okRes)
		if st := e.ensureTransportCoord().Status(t2+200, machine.id); st.Reason == transport.ReasonSecurityPending {
			t.Fatalf("expected direct status to leave ReasonSecurityPending after recovery, got %+v", st)
		}
	})
}
