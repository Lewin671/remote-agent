// Package testrelay provides a shared in-memory cryptographic relay fixture for
// Go tests in clientcore/sync and clientcore/app. All wire envelopes produced
// by this package are genuinely AES-256-GCM encrypted and Ed25519 signed using
// devicesec, with zero unsigned bypasses in production code.
package testrelay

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
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/pqverify"
	"github.com/Lewin671/remote-agent/clientcore/security"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

const ProjectPrefsObjectID = "project-prefs"

// Actor holds a deterministic Ed25519 + X25519 + ML-KEM-768 + ML-DSA-65 identity
// for a test client or machine.
type Actor struct {
	ID            string
	Ed            ed25519.PrivateKey
	EdPub         ed25519.PublicKey
	X             *ecdh.PrivateKey
	XPub          [32]byte
	MLKemSeed     []byte
	MLKemPub      []byte
	MLKemPubHash  devicesec.Hash
	MLDSASeed     []byte
	MLDSAPub      []byte
	MLDSAPubHash  devicesec.Hash
}

func newActor(t testing.TB, tag byte) Actor {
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
	return Actor{
		ID:           devicesec.ID(edPub),
		Ed:           edPriv,
		EdPub:        edPub,
		X:            xPriv,
		XPub:         xp,
		MLKemSeed:    mlkemSeed,
		MLKemPub:     mlkemPub,
		MLKemPubHash: mlkemHash,
		MLDSASeed:    mldsaSeed,
		MLDSAPub:     mldsaPub,
		MLDSAPubHash: mldsaHash,
	}
}

func (a Actor) member(k devicesec.Kind) devicesec.Member {
	return devicesec.Member{
		ID:           a.ID,
		EdPublic:     [32]byte(a.EdPub),
		XPublic:      a.XPub,
		Kind:         k,
		MLKemPubHash: a.MLKemPubHash,
	}
}

func buildTestPQState(
	t testing.TB,
	core devicesec.Core,
	secret []byte,
	prevSecret []byte,
	actors map[string]Actor,
	auth Actor,
	authPQPub, recPQPub []byte,
) (devicesec.State, []byte) {
	t.Helper()
	core.Version = devicesec.StateVersionPQ
	prepared, ch, err := devicesec.PreparePQCore(core, secret)
	if err != nil {
		t.Fatalf("PreparePQCore: %v", err)
	}
	wraps := make(map[string]devicesec.PQWrapKeyOutput, len(prepared.Members))
	for _, m := range prepared.Members {
		a, ok := actors[m.ID]
		if !ok {
			t.Fatalf("missing actor %s", m.ID)
		}
		info := devicesec.GrantHPKEInfo(prepared, ch, m.ID)
		ek, err := mlkem.NewEncapsulationKey768(a.MLKemPub)
		if err != nil {
			t.Fatalf("NewEncapsulationKey768(%s): %v", m.ID, err)
		}
		xp, err := ecdh.X25519().NewPublicKey(m.XPublic[:])
		if err != nil {
			t.Fatalf("NewPublicKey(%s): %v", m.ID, err)
		}
		hpk, err := hpke.NewHybridPublicKey(ek, xp)
		if err != nil {
			t.Fatalf("NewHybridPublicKey(%s): %v", m.ID, err)
		}
		enc, sender, err := hpke.NewSender(hpk, hpke.HKDFSHA256(), hpke.ExportOnly(), info)
		if err != nil {
			t.Fatalf("NewSender(%s): %v", m.ID, err)
		}
		wk, err := sender.Export(devicesec.PQGrantExportLabel, 32)
		if err != nil {
			t.Fatalf("Export(%s): %v", m.ID, err)
		}
		wraps[m.ID] = devicesec.PQWrapKeyOutput{Enc: enc, WrapKey: wk}
	}
	var prevSealed []byte
	if len(prevSecret) == 32 {
		prevSealed, err = devicesec.SealPQPrevSecret(secret, prevSecret, rand.Reader)
		if err != nil {
			t.Fatalf("SealPQPrevSecret: %v", err)
		}
	}
	u, err := devicesec.NewStateForCorePQ(prepared, secret, prevSealed, wraps, authPQPub, recPQPub)
	if err != nil {
		t.Fatalf("NewStateForCorePQ: %v", err)
	}
	sb, err := u.SigningBytes()
	if err != nil {
		t.Fatalf("SigningBytes: %v", err)
	}
	u.Signature = ed25519.Sign(auth.Ed, sb)
	h, err := u.Hash()
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	u.PQSignature, err = pqverify.SignWithSeed(auth.MLDSASeed, h[:], devicesec.PQStateSigContext)
	if err != nil {
		t.Fatalf("ML-DSA sign state: %v", err)
	}
	raw, err := u.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary: %v", err)
	}
	st, err := devicesec.ParseState(raw)
	if err != nil {
		t.Fatalf("ParseState: %v", err)
	}
	return st, raw
}

func buildTestPQLease(t testing.TB, head devicesec.State, auth Actor, nowMs uint64) []byte {
	t.Helper()
	lease, err := devicesec.NewLease(head, nowMs)
	if err != nil {
		t.Fatalf("NewLease: %v", err)
	}
	lb, err := lease.SigningBytes()
	if err != nil {
		t.Fatalf("lease SigningBytes: %v", err)
	}
	lease.Signature = ed25519.Sign(auth.Ed, lb)
	lease.PQSignature, err = pqverify.SignWithSeed(auth.MLDSASeed, lb, devicesec.PQLeaseContext)
	if err != nil {
		t.Fatalf("ML-DSA sign lease: %v", err)
	}
	raw, err := lease.MarshalBinary()
	if err != nil {
		t.Fatalf("lease MarshalBinary: %v", err)
	}
	return raw
}

// Fixture holds a complete real cryptographic security chain (1 client + N machines)
// and helpers for sealing wire relay responses and pumping Core security effects.
type Fixture struct {
	t testing.TB

	Account        string
	AccountPub     []byte
	Domain         devicesec.Hash
	Genesis        devicesec.Hash
	State          devicesec.State
	S0Raw          []byte
	S1Raw          []byte
	ExtraStates    [][]byte
	RecoveryProofs [][]byte
	LeaseRaw       []byte
	Secret         []byte

	Client   Actor
	Machines []Actor
	M1       string
	M2       string
	M3       string

	actorsByID   map[string]Actor
	sessionSeeds map[string][]byte
	sessionMach  map[string]string
}

// New constructs a Fixture with 1 authority client and 4 trusted machines (M1..M4).
func New(t testing.TB, nowMs int64) *Fixture {
	t.Helper()
	if nowMs <= 0 {
		nowMs = 1_791_078_000_000
	}
	client := newActor(t, 1)
	rec := newActor(t, 2)
	machines := []Actor{
		newActor(t, 11),
		newActor(t, 12),
		newActor(t, 13),
		newActor(t, 14),
	}
	byID := map[string]Actor{client.ID: client}
	for _, m := range machines {
		byID[m.ID] = m
	}
	dom := devicesec.Digest("testrelay-domain", []byte{1})
	curSec := bytes.Repeat([]byte{0x60}, 32)
	curState, s0Raw := buildTestPQState(t, devicesec.Core{
		Account:         client.ID,
		Domain:          dom,
		Epoch:           1,
		ContentEpoch:    1,
		IssuedAt:        uint64(nowMs),
		AuthorityID:     client.ID,
		AuthorityPQHash: client.MLDSAPubHash,
		RecoveryEd:      [32]byte(rec.EdPub),
		RecoveryPQHash:  rec.MLDSAPubHash,
		Members:         []devicesec.Member{client.member(devicesec.Client)},
	}, curSec, nil, byID, client, client.MLDSAPub, rec.MLDSAPub)
	gen, _ := curState.Hash()

	statesRaw := [][]byte{s0Raw}
	members := []devicesec.Member{client.member(devicesec.Client)}
	for i, m := range machines {
		members = append(members, m.member(devicesec.Machine))
		slices.SortFunc(members, func(a, b devicesec.Member) int { return cmp.Compare(a.ID, b.ID) })
		nextSec := bytes.Repeat([]byte{byte(0x61 + i)}, 32)
		ph, _ := curState.Hash()
		c := curState.Core
		c.Epoch = curState.Core.Epoch + 1
		c.Parent = ph
		c.ContentEpoch = curState.Core.ContentEpoch + 1
		c.IssuedAt = uint64(nowMs + int64(i+1))
		c.Members = slices.Clone(members)
		st, raw := buildTestPQState(t, c, nextSec, curSec, byID, client, nil, nil)
		statesRaw = append(statesRaw, raw)
		curState = st
		curSec = nextSec
	}
	leaseRaw := buildTestPQLease(t, curState, client, uint64(nowMs+10))

	return &Fixture{
		t:            t,
		Account:      client.ID,
		Domain:       dom,
		Genesis:      gen,
		State:        curState,
		S0Raw:        statesRaw[0],
		S1Raw:        statesRaw[1],
		ExtraStates:  statesRaw[2:],
		LeaseRaw:     leaseRaw,
		Secret:       curSec,
		Client:       client,
		Machines:     machines,
		M1:           machines[0].ID,
		M2:           machines[1].ID,
		M3:           machines[2].ID,
		actorsByID:   byID,
		sessionSeeds: make(map[string][]byte),
		sessionMach:  make(map[string]string),
	}
}

// DetEntropy returns deterministic random bytes for Core entropy seeding.
func DetEntropy(n int) []byte {
	out := make([]byte, n)
	for off := 0; off < len(out); off += sha256.Size {
		var ctr [8]byte
		binary.LittleEndian.PutUint64(ctr[:], uint64(off/sha256.Size+1))
		sum := sha256.Sum256(ctr[:])
		copy(out[off:], sum[:])
	}
	return out
}

// PersistedRecord builds a valid security.PersistedRecord for the fixture's client.
func (f *Fixture) PersistedRecord() *security.PersistedRecord {
	var sec [32]byte
	copy(sec[:], f.Secret)
	states := [][]byte{f.S0Raw, f.S1Raw}
	states = append(states, f.ExtraStates...)
	acctPub := f.AccountPub
	if len(acctPub) == 0 {
		acctPub = f.Client.EdPub
	}
	return &security.PersistedRecord{
		Server: "https://relay.example.com",
		Pin: devicesec.Pin{
			Account: f.Account,
			Domain:  f.Domain,
			Genesis: f.Genesis,
		},
		AccountPublicKey: append([]byte(nil), acctPub...),
		MemberID:         f.Client.ID,
		Member:           true,
		States:           states,
		RecoveryProofs:   f.RecoveryProofs,
		Lease:            f.LeaseRaw,
		ContentKeys: []security.ContentKeyEntry{{
			Epoch:  f.State.Core.ContentEpoch,
			Secret: sec,
		}},
		DeviceMLKemPub:    slices.Clone(f.Client.MLKemPub),
		AuthorityMLDSAPub: slices.Clone(f.Client.MLDSAPub),
	}
}

// Bootstrap configures and bootstraps any sync.Engine or app.Core via dispatch,
// leaving it authenticated and with the real devicesec chain loaded.
func (f *Fixture) Bootstrap(dispatch func(*corev1.Event) []*corev1.Effect, nowMs int64) {
	f.t.Helper()
	raw, err := f.PersistedRecord().Encode()
	if err != nil {
		f.t.Fatal(err)
	}
	ids := make([]string, 32)
	floats := make([]float64, 32)
	for i := range ids {
		ids[i] = fmt.Sprintf("id-%d", i+1)
		floats[i] = 0.5
	}
	dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:   ids,
				UnitFloats:  floats,
				RandomBytes: DetEntropy(8192),
			},
		}}},
	})
	dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      f.Account,
				DeviceId:     f.Client.ID,
				Server:       "https://relay.example.com",
				InlineCrypto: true,
				Foreground:   true,
			},
		}}},
	})
	bootEffs := dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityAction{
			SecurityAction: &corev1.SecurityWorkflowActionEvent{
				ActionId: 1,
				Action:   &corev1.SecurityWorkflowActionEvent_Bootstrap{Bootstrap: &corev1.SecurityActionEmpty{}},
			},
		}}},
	})
	var storOp uint64
	for _, eff := range bootEffs {
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil {
			storOp = st.OpId
		}
	}
	if storOp == 0 {
		f.t.Fatal("testrelay.Bootstrap: expected SecurityStorageEffect")
	}
	storEffs := dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:           storOp,
				HasDeviceEd:    true,
				DeviceEdPub:    slices.Clone(f.Client.EdPub),
				HasDeviceX:     true,
				DeviceXPub:     slices.Clone(f.Client.XPub[:]),
				HasDeviceMlkem: true,
				DeviceMlkemPub: slices.Clone(f.Client.MLKemPub),
				HasDeviceMldsa: true,
				DeviceMldsaPub: slices.Clone(f.Client.MLDSAPub),
				Entries: []*corev1.SecurityStorageEntry{{
					Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
					Key:      "record",
					Revision: "rev-1",
					Data:     raw,
				}},
			},
		}}},
	})
	f.Pump(dispatch, nowMs, storEffs)
}

// Pump answers SecurityKeySign, SecurityKeyAgree, SecurityCryptoBatch, and auth
// RelayRpcEffect (GET_CHALLENGE / LOGIN / GET_SECURITY_STATES) emitted by Core/Engine.
func (f *Fixture) Pump(dispatch func(*corev1.Event) []*corev1.Effect, nowMs int64, initEffs []*corev1.Effect) []*corev1.Effect {
	f.t.Helper()
	all := append([]*corev1.Effect(nil), initEffs...)
	for i := 0; i < len(all); i++ {
		eff := all[i]
		switch _dom := eff.GetDomain().(type) {
		case *corev1.Effect_Security:
			switch k := _dom.Security.GetEffect().(type) {
			case *corev1.SecurityEffect_SecurityKeySign:
				var sig []byte
				if k.SecurityKeySign.KeyKind == corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLDSA {
					var err error
					sig, err = pqverify.SignWithSeed(f.Client.MLDSASeed, k.SecurityKeySign.Message, k.SecurityKeySign.Context)
					if err != nil {
						f.t.Fatal(err)
					}
				} else {
					sig = ed25519.Sign(f.Client.Ed, k.SecurityKeySign.Message)
				}
				all = append(all, dispatch(&corev1.Event{
					NowMs: nowMs,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
						SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: k.SecurityKeySign.OpId, Signature: sig},
					}}},
				})...)
			case *corev1.SecurityEffect_SecurityKeyAgree:
				var shared []byte
				var err error
				if k.SecurityKeyAgree.MlkemKeyKind != corev1.SecurityKeyKind_SECURITY_KEY_KIND_UNSPECIFIED {
					var dk *mlkem.DecapsulationKey768
					dk, err = mlkem.NewDecapsulationKey768(f.Client.MLKemSeed)
					if err == nil {
						var priv hpke.PrivateKey
						priv, err = hpke.NewHybridPrivateKey(dk, f.Client.X)
						if err == nil {
							var rec *hpke.Recipient
							rec, err = hpke.NewRecipient(k.SecurityKeyAgree.PeerPublic, priv, hpke.HKDFSHA256(), hpke.ExportOnly(), k.SecurityKeyAgree.Info)
							if err == nil {
								shared, err = rec.Export(string(k.SecurityKeyAgree.ExportLabel), 32)
							}
						}
					}
				} else {
					var peer *ecdh.PublicKey
					peer, err = ecdh.X25519().NewPublicKey(k.SecurityKeyAgree.PeerPublic)
					if err == nil {
						shared, err = f.Client.X.ECDH(peer)
					}
				}
				if err != nil {
					f.t.Fatal(err)
				}
				all = append(all, dispatch(&corev1.Event{
					NowMs: nowMs,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{
						SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: k.SecurityKeyAgree.OpId, Shared: shared},
					}}},
				})...)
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
				all = append(all, dispatch(&corev1.Event{
					NowMs: nowMs,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityCryptoBatchDone{
						SecurityCryptoBatchDone: &corev1.SecurityCryptoBatchDoneEvent{OpId: k.SecurityCryptoBatch.OpId, Results: results},
					}}},
				})...)
			}
		case *corev1.Effect_Transport:
			switch k := _dom.Transport.GetEffect().(type) {
			case *corev1.TransportEffect_RelayRpc:
				switch k.RelayRpc.Method {
				case corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ:
					all = append(all, dispatch(&corev1.Event{
						NowMs: nowMs,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: k.RelayRpc.OpId, RelayEpoch: "test-epoch"},
						}}},
					})...)
				case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
					resp := MarshalStd(&v1.GetChallengeResponse{
						Challenge: bytes.Repeat([]byte{0x42}, 32),
					})
					all = append(all, dispatch(&corev1.Event{
						NowMs: nowMs,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: k.RelayRpc.OpId, ResponseBytes: resp},
						}}},
					})...)
				case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN:
					resp := MarshalStd(&v1.LoginResponse{
						Token:     "test-token",
						ExpiresMs: nowMs + 86_400_000,
					})
					all = append(all, dispatch(&corev1.Event{
						NowMs: nowMs,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: k.RelayRpc.OpId, ResponseBytes: resp},
						}}},
					})...)
				case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
					respStates := []*v1.SecurityState{
						{State: f.S0Raw},
						{State: f.S1Raw},
					}
					for _, extra := range f.ExtraStates {
						respStates = append(respStates, &v1.SecurityState{State: extra})
					}
					resp := MarshalStd(&v1.GetSecurityStatesResponse{
						States:    respStates,
						HeadEpoch: f.State.Core.Epoch,
						Lease:     f.LeaseRaw,
					})
					all = append(all, dispatch(&corev1.Event{
						NowMs: nowMs,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: k.RelayRpc.OpId, ResponseBytes: resp},
						}}},
					})...)
				}
			}
		}

	}
	return all
}

func (f *Fixture) actorFor(id string) Actor {
	if a, ok := f.actorsByID[id]; ok {
		return a
	}
	f.t.Fatalf("testrelay: unknown actor ID %q (use fx.Client.ID, fx.M1, fx.M2, fx.M3, ...)", id)
	return Actor{}
}

func (f *Fixture) sessionSeed(sid string) []byte {
	if s, ok := f.sessionSeeds[sid]; ok {
		return s
	}
	sum := sha256.Sum256([]byte("session-seed:" + sid))
	s := append([]byte(nil), sum[:]...)
	f.sessionSeeds[sid] = s
	return s
}

// OpenEnvelope decrypts a wire envelope sealed with f.Secret (e.g. ProjectPrefs, MachineMeta).
func (f *Fixture) OpenEnvelope(env *v1.Envelope) []byte {
	f.t.Helper()
	if env == nil {
		f.t.Fatal("testrelay.OpenEnvelope: nil envelope")
	}
	hdr, err := devicesec.ParseHeader(env.SecurityHeader)
	if err != nil {
		f.t.Fatalf("testrelay.OpenEnvelope: parse header: %v", err)
	}
	key, err := devicesec.DeriveKey(f.Secret, nil, hdr)
	if err != nil {
		f.t.Fatalf("testrelay.OpenEnvelope: content key: %v", err)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		f.t.Fatal(err)
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		f.t.Fatal(err)
	}
	pt, err := aead.Open(nil, env.Nonce, env.Ciphertext, env.SecurityHeader)
	if err != nil {
		f.t.Fatalf("testrelay.OpenEnvelope: aead open: %v", err)
	}
	return pt
}

// NewWithRecovery builds a Fixture whose head state (S2) is an account recovery
// from S1, retaining only S2's content key in PersistedRecord so events sealed
// under S1 produce security.ErrRecoveryHistoryUnavailable (UnavailableEventWire).
func NewWithRecovery(t testing.TB, nowMs int64) (*Fixture, func(sid, mid string, seq uint64) *v1.StoredEvent) {
	t.Helper()
	if nowMs <= 0 {
		nowMs = 1_791_078_000_000
	}
	oldClient := newActor(t, 3)
	client := newActor(t, 1)
	rec1 := newActor(t, 2)
	rec2 := newActor(t, 4)
	machines := []Actor{
		newActor(t, 11),
		newActor(t, 12),
		newActor(t, 13),
		newActor(t, 14),
	}
	allActors := map[string]Actor{oldClient.ID: oldClient, client.ID: client}
	for _, m := range machines {
		allActors[m.ID] = m
	}
	dom := devicesec.Digest("testrelay-recovery-domain", []byte{1})
	curSec := bytes.Repeat([]byte{0x4a}, 32)
	curState, s0Raw := buildTestPQState(t, devicesec.Core{
		Account:         oldClient.ID,
		Domain:          dom,
		Epoch:           1,
		ContentEpoch:    1,
		IssuedAt:        uint64(nowMs),
		AuthorityID:     oldClient.ID,
		AuthorityPQHash: oldClient.MLDSAPubHash,
		RecoveryEd:      [32]byte(rec1.EdPub),
		RecoveryPQHash:  rec1.MLDSAPubHash,
		Members:         []devicesec.Member{oldClient.member(devicesec.Client)},
	}, curSec, nil, allActors, oldClient, oldClient.MLDSAPub, rec1.MLDSAPub)
	gen, _ := curState.Hash()

	statesRaw := [][]byte{s0Raw}
	mems1 := []devicesec.Member{oldClient.member(devicesec.Client)}
	for i, m := range machines {
		mems1 = append(mems1, m.member(devicesec.Machine))
		slices.SortFunc(mems1, func(a, b devicesec.Member) int { return cmp.Compare(a.ID, b.ID) })
		nextSec := bytes.Repeat([]byte{byte(0x50 + i)}, 32)
		ph, _ := curState.Hash()
		c := curState.Core
		c.Epoch = curState.Core.Epoch + 1
		c.Parent = ph
		c.ContentEpoch = curState.Core.ContentEpoch + 1
		c.IssuedAt = uint64(nowMs + int64(i+1))
		c.Members = slices.Clone(mems1)
		st, raw := buildTestPQState(t, c, nextSec, curSec, allActors, oldClient, nil, nil)
		statesRaw = append(statesRaw, raw)
		curState = st
		curSec = nextSec
	}
	s1 := curState
	sec1 := curSec

	sec2 := bytes.Repeat([]byte{0x7a}, 32)
	mems2 := []devicesec.Member{client.member(devicesec.Client)}
	for _, m := range machines {
		mems2 = append(mems2, m.member(devicesec.Machine))
	}
	slices.SortFunc(mems2, func(a, b devicesec.Member) int { return cmp.Compare(a.ID, b.ID) })
	ph1, _ := s1.Hash()
	c2 := s1.Core
	c2.Epoch = s1.Core.Epoch + 1
	c2.Parent = ph1
	c2.ContentEpoch = s1.Core.ContentEpoch + 1
	c2.IssuedAt = uint64(nowMs + 10)
	c2.AuthorityID = client.ID
	c2.AuthorityPQHash = client.MLDSAPubHash
	c2.RecoveryEd = [32]byte(rec2.EdPub)
	c2.RecoveryPQHash = rec2.MLDSAPubHash
	c2.Members = mems2
	c2.Removed = append(slices.Clone(s1.Core.Removed), oldClient.ID)
	s2, s2Raw := buildTestPQState(t, c2, sec2, nil, allActors, client, client.MLDSAPub, rec2.MLDSAPub)
	stmtU, err := devicesec.NewRecoveryStatement(s1, s2, rand.Reader)
	if err != nil {
		t.Fatalf("NewRecoveryStatement: %v", err)
	}
	stmtSB, _ := stmtU.SigningBytes()
	stmtU.Signature = ed25519.Sign(rec1.Ed, stmtSB)
	stmtU.PQSignature, err = pqverify.SignWithSeed(rec1.MLDSASeed, stmtSB, devicesec.PQRecoveryContext)
	if err != nil {
		t.Fatalf("ML-DSA sign recovery: %v", err)
	}
	stmtRaw, _ := stmtU.MarshalBinary()
	statesRaw = append(statesRaw, s2Raw)
	proofs := make([][]byte, len(statesRaw))
	proofs[len(proofs)-1] = stmtRaw

	leaseRaw := buildTestPQLease(t, s2, client, uint64(nowMs+10))

	byID := map[string]Actor{client.ID: client}
	for _, m := range machines {
		byID[m.ID] = m
	}
	fx := &Fixture{
		t:              t,
		Account:        oldClient.ID,
		AccountPub:     append([]byte(nil), oldClient.EdPub...),
		Domain:         dom,
		Genesis:        gen,
		State:          s2,
		S0Raw:          statesRaw[0],
		S1Raw:          statesRaw[1],
		ExtraStates:    statesRaw[2:],
		RecoveryProofs: proofs,
		LeaseRaw:       leaseRaw,
		Secret:         sec2,
		Client:         client,
		Machines:       machines,
		M1:             machines[0].ID,
		M2:             machines[1].ID,
		M3:             machines[2].ID,
		actorsByID:     byID,
		sessionSeeds:   make(map[string][]byte),
		sessionMach:    make(map[string]string),
	}
	preRec := func(sid, mid string, seq uint64) *v1.StoredEvent {
		t.Helper()
		sh1, _ := s1.Hash()
		evRaw := MarshalStd((&v1.Event{Seq: seq, SessionId: sid, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "old"}}}))
		hdr := devicesec.Header{
			Account:      s1.Core.Account,
			Domain:       dom,
			Epoch:        s1.Core.Epoch,
			State:        sh1,
			ContentEpoch: s1.Core.ContentEpoch,
			Sender:       fx.actorFor(mid).ID,
			Kind:         devicesec.Event.Kind(),
			Purpose:      devicesec.Event,
			Machine:      mid,
			Session:      sid,
			Seq:          seq,
		}
		hb, key, nonce, err := devicesec.PrepareCiphertext(sec1, fx.sessionSeed(sid), hdr, len(evRaw), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		blk, _ := aes.NewCipher(key)
		aead, _ := cipher.NewGCM(blk)
		ct, om, err := devicesec.AssembleCiphertext(hb, nonce, aead.Seal(nil, nonce, evRaw, hb))
		if err != nil {
			t.Fatal(err)
		}
		ct.Origin = ed25519.Sign(fx.actorFor(mid).Ed, om)
		env, err := security.ToProtoEnvelope(ct)
		if err != nil {
			t.Fatal(err)
		}
		return &v1.StoredEvent{Seq: seq, Envelope: env}
	}
	return fx, preRec
}

// Seal seals plaintext with real AES-256-GCM + Ed25519 under the fixture's active state.
func (f *Fixture) Seal(signer Actor, seed, plain []byte, purpose devicesec.Purpose, machineID, sessionID, reqID string, seq uint64) *v1.Envelope {
	f.t.Helper()
	sh, _ := f.State.Hash()
	hdr := devicesec.Header{
		Account:      f.State.Core.Account,
		Domain:       f.Domain,
		Epoch:        f.State.Core.Epoch,
		State:        sh,
		ContentEpoch: f.State.Core.ContentEpoch,
		Sender:       signer.ID,
		Kind:         purpose.Kind(),
		Purpose:      purpose,
		Machine:      machineID,
		Session:      sessionID,
		Request:      reqID,
		Seq:          seq,
	}
	hb, key, nonce, err := devicesec.PrepareCiphertext(f.Secret, seed, hdr, len(plain), rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	blk, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(blk)
	ct, om, err := devicesec.AssembleCiphertext(hb, nonce, aead.Seal(nil, nonce, plain, hb))
	if err != nil {
		f.t.Fatal(err)
	}
	ct.Origin = ed25519.Sign(signer.Ed, om)
	env, err := security.ToProtoEnvelope(ct)
	if err != nil {
		f.t.Fatal(err)
	}
	return env
}

func (f *Fixture) MachineWire(id string, online bool, lastSeenMs int64, meta *v1.MachineMeta) *v1.Machine {
	m := &v1.Machine{Id: id, Online: online, LastSeenMs: lastSeenMs}
	if meta != nil {
		m.Meta = f.Seal(f.actorFor(id), nil, MarshalStd(meta), devicesec.MachineMeta, id, "", "", 1)
	}
	return m
}

func (f *Fixture) SessionWire(sid, mid string, lastSeq uint64, updatedMs, endedMs int64, meta *v1.Session, cp *v1.LiveSnapshot) *v1.RemoteSession {
	f.sessionMach[sid] = mid
	seed := f.sessionSeed(sid)
	signer := f.actorFor(mid)
	rs := &v1.RemoteSession{
		SessionId: sid,
		MachineId: mid,
		LastSeq:   lastSeq,
		UpdatedMs: updatedMs,
		EndedMs:   endedMs,
		Key:       f.Seal(signer, nil, seed, devicesec.SessionKey, mid, sid, "", 1),
	}
	var m *v1.Session
	if meta != nil {
		m = proto.CloneOf(meta)
	} else if cp != nil {
		m = &v1.Session{Id: sid}
	}
	if m != nil {
		if m.Id == "" {
			m.Id = sid
		}
		if cp != nil {
			cpCopy := proto.CloneOf(cp)
			if cpCopy.Session == nil {
				cpCopy.Session = &v1.Session{Id: sid, LastSeq: lastSeq}
			} else if cpCopy.Session.Id == "" {
				cpCopy.Session.Id = sid
			}
			maxSeq := max(lastSeq, cpCopy.Session.LastSeq)
			for _, a := range cpCopy.Actions {
				if a != nil {
					if a.SessionId == "" {
						a.SessionId = sid
					}
					if a.Seq > maxSeq {
						maxSeq = a.Seq
					}
				}
			}
			if m.LastSeq < maxSeq {
				m.LastSeq = maxSeq
			}
			m.CurrentCheckpoint = MarshalStd(cpCopy)
		}
		rs.Meta = f.Seal(signer, nil, MarshalStd(m), devicesec.SessionMeta, mid, sid, "", 1)
	}
	return rs
}

func (f *Fixture) DeviceWire(id string, kind v1.DeviceKind, createdMs, lastSeenMs int64, metaRev uint64, meta *v1.DeviceMeta) *v1.Device {
	d := &v1.Device{
		Id:         id,
		Kind:       kind,
		CreatedMs:  createdMs,
		LastSeenMs: lastSeenMs,
	}
	if meta != nil {
		if metaRev == 0 {
			metaRev = 1
		}
		signer, ok := f.actorsByID[id]
		if !ok {
			signer = f.Client
		}
		d.Meta = f.Seal(signer, nil, MarshalStd(meta), devicesec.DeviceMeta, "", "", id, metaRev)
	}
	return d
}

func (f *Fixture) PrefsWire(rev uint64, prefs *v1.ProjectPrefs) *v1.AccountPrefsObject {
	obj := &v1.AccountPrefsObject{
		ObjectId: ProjectPrefsObjectID,
		Revision: rev,
	}
	if prefs != nil {
		obj.Envelope = f.Seal(f.Client, nil, MarshalStd(prefs), devicesec.Prefs, "", "", ProjectPrefsObjectID, rev)
	}
	return obj
}

func (f *Fixture) StoredEventWire(sid string, seq uint64, ev *v1.Event) *v1.StoredEvent {
	mid := f.sessionMach[sid]
	if mid == "" {
		mid = f.M1
	}
	return f.StoredEventWireForMachine(sid, mid, seq, ev)
}

func (f *Fixture) StoredEventWireForMachine(sid, mid string, seq uint64, ev *v1.Event) *v1.StoredEvent {
	if ev == nil {
		ev = &v1.Event{
			Seq:       seq,
			SessionId: sid,
			Kind:      &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "ev"}},
		}
	} else {
		evCopy := proto.CloneOf(ev)
		if evCopy.Seq == 0 {
			evCopy.Seq = seq
		}
		if evCopy.SessionId == "" {
			evCopy.SessionId = sid
		}
		if evCopy.Kind == nil {
			evCopy.Kind = &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "ev"}}
		}
		ev = evCopy
	}
	env := f.Seal(f.actorFor(mid), f.sessionSeed(sid), MarshalStd(ev), devicesec.Event, mid, sid, "", seq)
	return &v1.StoredEvent{Seq: seq, Envelope: env}
}

func (f *Fixture) SessionSnapshotWire(sid string, snap *v1.SessionHistorySnapshot) *v1.Envelope {
	mid := f.sessionMach[sid]
	if mid == "" {
		mid = f.M1
	}
	return f.SessionSnapshotWireForMachine(sid, mid, snap)
}

func (f *Fixture) SessionSnapshotWireForMachine(sid, mid string, snap *v1.SessionHistorySnapshot) *v1.Envelope {
	return f.Seal(f.actorFor(mid), f.sessionSeed(sid), MarshalStd(snap), devicesec.SessionSnapshot, mid, sid, "", snap.GetThroughSeq())
}

func (f *Fixture) SessionSeed(sid string) []byte {
	return f.sessionSeed(sid)
}

// ---- Standard wire marshaling helpers (shared by sync and app tests) ----

func MarshalStd(m proto.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		panic(err)
	}
	return b
}

func MustRaw[T any, PT interface {
	*T
	proto.Message
}](m PT) []byte {
	if m == nil {
		return nil
	}
	return MarshalStd(m)
}

func MustRawSlice[T any, PT interface {
	*T
	proto.Message
}](ms []PT) [][]byte {
	if len(ms) == 0 {
		return nil
	}
	out := make([][]byte, 0, len(ms))
	for _, m := range ms {
		if m != nil {
			out = append(out, MustRaw(m))
		}
	}
	return out
}

func ToStdEnv(e *v1.Envelope) *v1.Envelope { return e }

func FromStdEnv(e *v1.Envelope) *v1.Envelope { return e }

func ToStdSession(s *v1.RemoteSession) *v1.RemoteSession { return s }

func MarshalListMachinesResp(ms []*v1.Machine) []byte {
	return MarshalStd(&v1.ListMachinesResponse{Machines: ms})
}

func MarshalListSessionsResp(ss []*v1.RemoteSession, next *v1.SessionCursor) []byte {
	return MarshalStd(&v1.ListRemoteSessionsResponse{Sessions: ss, Next: next})
}

func MarshalListDevicesResp(ds []*v1.Device) []byte {
	return MarshalStd(&v1.ListDevicesResponse{Devices: ds})
}

func MarshalGetEventsResp(evs []*v1.StoredEvent, more bool) []byte {
	return MarshalStd(&v1.GetEventsResponse{Events: evs, More: more})
}

func MarshalGetPrefsResp(obj *v1.AccountPrefsObject) []byte {
	return MarshalStd(&v1.GetAccountPrefsResponse{Object: obj})
}

func MarshalPutPrefsResp(applied bool, obj *v1.AccountPrefsObject) []byte {
	return MarshalStd(&v1.PutAccountPrefsResponse{Applied: applied, Object: obj})
}

func MarshalForwardResp(attemptID, out, reason string, res *v1.Envelope) []byte {
	return MarshalStd(&v1.ForwardResponse{
		AttemptId: attemptID, Outcome: out, Reason: reason, Result: res,
	})
}

func MarshalServerFrame(sf *v1.ServerFrame) []byte {
	if sf == nil {
		return nil
	}
	return MarshalStd(sf)
}

func RawFrame(legID uint64, sf *v1.ServerFrame) *corev1.Event_Transport {
	return &corev1.Event_Transport{
		Transport: &corev1.TransportEvent{
			Event: &corev1.TransportEvent_StreamRawFrame{
				StreamRawFrame: &corev1.StreamRawFrameEvent{
					LegId:          legID,
					RawServerFrame: MarshalServerFrame(sf),
				},
			},
		},
	}
}

func RawStdFrame(legID uint64, sf *v1.ServerFrame) *corev1.Event_Transport {
	return &corev1.Event_Transport{
		Transport: &corev1.TransportEvent{
			Event: &corev1.TransportEvent_StreamRawFrame{
				StreamRawFrame: &corev1.StreamRawFrameEvent{
					LegId:          legID,
					RawServerFrame: MarshalStd(sf),
				},
			},
		},
	}
}

func MachineUpdatedFrame(legID uint64, m *v1.Machine) *corev1.Event_Transport {
	return RawStdFrame(legID, &v1.ServerFrame{
		Kind: &v1.ServerFrame_MachineUpdated{MachineUpdated: &v1.MachineUpdated{Machine: m}},
	})
}

func SessionUpdatedFrame(legID uint64, s *v1.RemoteSession) *corev1.Event_Transport {
	return RawStdFrame(legID, &v1.ServerFrame{
		Kind: &v1.ServerFrame_SessionUpdated{SessionUpdated: &v1.SessionUpdated{Session: s}},
	})
}

func EventsAppendedFrame(legID uint64, sid string, evs ...*v1.StoredEvent) *corev1.Event_Transport {
	return RawStdFrame(legID, &v1.ServerFrame{
		Kind: &v1.ServerFrame_EventsAppended{EventsAppended: &v1.EventsAppended{SessionId: sid, Events: evs}},
	})
}

// RefreshOps holds the 3+1 RelayRpc op IDs emitted when Core refreshes lists.
type RefreshOps struct {
	Machines uint64
	Sessions uint64
	Devices  uint64
	Prefs    uint64
}

func FindRefreshOps(effs []*corev1.Effect) RefreshOps {
	var ops RefreshOps
	for _, eff := range effs {
		if r := eff.GetTransport().GetRelayRpc(); r != nil {
			switch r.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES:
				ops.Machines = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS:
				ops.Sessions = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
				ops.Devices = r.OpId
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS:
				ops.Prefs = r.OpId
			}
		}
	}
	return ops
}

func MustFindRefreshOps(t testing.TB, effs []*corev1.Effect) RefreshOps {
	t.Helper()
	ops := FindRefreshOps(effs)
	if ops.Machines == 0 || ops.Sessions == 0 || ops.Devices == 0 {
		t.Fatalf("expected all 3 refresh relay RPCs (machines=%d sessions=%d devices=%d)", ops.Machines, ops.Sessions, ops.Devices)
	}
	return ops
}

func FindRelayRpc(effs []*corev1.Effect, method corev1.RelayRpcMethod) *corev1.RelayRpcEffect {
	for _, eff := range effs {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == method {
			return r
		}
	}
	return nil
}

func FindGetEventsOp(effs []*corev1.Effect, sid string) (uint64, uint64) {
	for _, eff := range effs {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_EVENTS {
			var req v1.GetEventsRequest
			if proto.Unmarshal(r.RequestBytes, &req) == nil && (sid == "" || req.SessionId == sid) {
				return r.OpId, req.AfterSeq
			}
		}
	}
	return 0, 0
}

func FindOpenStreamLeg(effs []*corev1.Effect) uint64 {
	for _, eff := range effs {
		if os := eff.GetTransport().GetOpenStream(); os != nil {
			return os.LegId
		}
	}
	return 0
}

// ---- Core-native SeedDemoWorld builders for screen/app UI tests ----

func DemoMachine(id string, online bool, lastSeenMs int64, meta *v1.MachineMeta) *corev1.DemoMachine {
	dm := &corev1.DemoMachine{MachineId: id, Online: online, LastSeenMs: lastSeenMs}
	if meta != nil {
		dm.RawMeta = MarshalStd(meta)
	}
	return dm
}

func DemoSession(sid, mid string, lastSeq uint64, updatedMs, endedMs int64, meta *v1.Session, cp *v1.LiveSnapshot) *corev1.DemoSession {
	ds := &corev1.DemoSession{
		SessionId:     sid,
		MachineId:     mid,
		LastSeq:       lastSeq,
		UpdatedMs:     updatedMs,
		ListedEndedMs: endedMs,
	}
	if meta != nil {
		mCopy := proto.CloneOf(meta)
		if mCopy.Id == "" {
			mCopy.Id = sid
		}
		ds.RawMeta = MarshalStd(mCopy)
	}
	if cp != nil {
		cpCopy := proto.CloneOf(cp)
		if cpCopy.Session == nil {
			cpCopy.Session = &v1.Session{Id: sid, LastSeq: lastSeq}
		} else if cpCopy.Session.Id == "" {
			cpCopy.Session.Id = sid
		}
		for _, a := range cpCopy.Actions {
			if a != nil && a.SessionId == "" {
				a.SessionId = sid
			}
		}
		ds.RawCheckpoint = MarshalStd(cpCopy)
	}
	return ds
}

func DemoSessionEvents(sid string, evs ...*v1.Event) *corev1.DemoSessionEvents {
	se := &corev1.DemoSessionEvents{SessionId: sid}
	for _, ev := range evs {
		if ev == nil {
			continue
		}
		cp := proto.CloneOf(ev)
		if cp.SessionId == "" {
			cp.SessionId = sid
		}
		se.RawEvents = append(se.RawEvents, MarshalStd(cp))
	}
	return se
}

func DemoSessionEventsSeq(sid string, seq uint64, ev *v1.Event) *corev1.DemoSessionEvents {
	if ev == nil {
		ev = &v1.Event{Seq: seq, SessionId: sid}
	} else {
		cp := proto.CloneOf(ev)
		if cp.Seq == 0 {
			cp.Seq = seq
		}
		if cp.SessionId == "" {
			cp.SessionId = sid
		}
		ev = cp
	}
	return &corev1.DemoSessionEvents{SessionId: sid, RawEvents: [][]byte{MarshalStd(ev)}}
}

func seedDemoEvent(ev *corev1.SeedDemoWorldEvent) *corev1.Event_Security {
	return &corev1.Event_Security{
		Security: &corev1.SecurityEvent{
			Event: &corev1.SecurityEvent_SeedDemoWorld{SeedDemoWorld: ev},
		},
	}
}

func DemoMachineEvent(ms ...*corev1.DemoMachine) *corev1.Event_Security {
	return seedDemoEvent(&corev1.SeedDemoWorldEvent{Machines: ms})
}

func DemoSessionEvent(ss ...*corev1.DemoSession) *corev1.Event_Security {
	return seedDemoEvent(&corev1.SeedDemoWorldEvent{Sessions: ss})
}

func DemoEventsEvent(sid string, evs ...*v1.Event) *corev1.Event_Security {
	return seedDemoEvent(&corev1.SeedDemoWorldEvent{
		SessionEvents: []*corev1.DemoSessionEvents{DemoSessionEvents(sid, evs...)},
	})
}

func DemoPrefsEvent(rev uint64, prefs *v1.ProjectPrefs) *corev1.Event_Security {
	var raw []byte
	if prefs != nil {
		raw = MarshalStd(prefs)
	}
	return seedDemoEvent(&corev1.SeedDemoWorldEvent{
		RawPrefs:      raw,
		PrefsRevision: rev,
	})
}

// ConnectErrorResult constructs a raw HTTP Connect JSON RelayRpcResultEvent matching
// the real shell byte-pipe wire format for tests.
func ConnectErrorResult(opID uint64, code int32, msg string, details ...security.RpcErrorDetail) *corev1.RelayRpcResultEvent {
	obj := map[string]any{
		"code":    security.ConnectCodeName(code),
		"message": msg,
	}
	if len(details) > 0 {
		ds := make([]map[string]string, 0, len(details))
		for _, d := range details {
			ds = append(ds, map[string]string{
				"type":  d.TypeName,
				"value": base64.RawStdEncoding.EncodeToString(d.Value),
			})
		}
		obj["details"] = ds
	}
	raw, _ := json.Marshal(obj)
	return &corev1.RelayRpcResultEvent{
		OpId:         opID,
		HttpStatus:   500,
		ContentType:  "application/json",
		RawErrorBody: raw,
	}
}
