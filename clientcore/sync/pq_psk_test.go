package sync

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/mlkem"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/security"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

func pendingKeyAgree(effects []*corev1.Effect) *corev1.SecurityKeyAgreeEffect {
	var pending *corev1.SecurityKeyAgreeEffect
	for _, eff := range effects {
		if ka := eff.GetSecurity().GetSecurityKeyAgree(); ka != nil {
			pending = ka
		}
	}
	return pending
}

// TestPQHeadPushesPeerPSKToTransportOnceContentKeyUnlocks: on a PQ head the
// transport must not get a codec while the content key is locked, and must get
// one (carrying the peerwire psk) once the hybrid key agreement unlocks it. The
// second half covers a head that moves to a new content epoch while the device
// stays a loaded member: nothing but the psk changes, and the transport must
// still be told. The fixtures come from security.TestUpdatePQSyncFixture.
func TestPQHeadPushesPeerPSKToTransportOnceContentKeyUnlocks(t *testing.T) {
	read := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	initialRaw := read("pq_client_record.bin")
	rec, err := security.DecodePersistedRecord(initialRaw)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := security.DecodePersistedRecord(read("pq_client_record_rotated.bin"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		NowMs     int64  `json:"now_ms"`
		EdSeedHex string `json:"ed_seed_hex"`
		XPrivHex  string `json:"x_priv_hex"`
		MLKEMHex  string `json:"mlkem_dk_hex"`
	}
	if err := json.Unmarshal(read("pq_client_keys.json"), &m); err != nil {
		t.Fatal(err)
	}
	dec := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	edPriv := ed25519.NewKeyFromSeed(dec(m.EdSeedHex))
	xPriv, err := ecdh.X25519().NewPrivateKey(dec(m.XPrivHex))
	if err != nil {
		t.Fatal(err)
	}
	dk, err := mlkem.NewDecapsulationKey768(dec(m.MLKEMHex))
	if err != nil {
		t.Fatal(err)
	}
	actor := syncTestActor{id: rec.MemberID, ed: edPriv, edP: edPriv.Public().(ed25519.PublicKey), x: xPriv, mlkem: dk, holdAgree: true}
	copy(actor.xPub[:], xPriv.PublicKey().Bytes())
	nowMs := m.NowMs + 1000

	e := NewEngine()
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{Account: rec.Pin.Account, DeviceId: rec.MemberID, Server: rec.Server, InlineCrypto: true, Foreground: true},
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
		t.Fatal("expected bootstrap storage effect")
	}
	_, storRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:        storOp,
				HasDeviceEd: true,
				HasDeviceX:  true,
				Entries: []*corev1.SecurityStorageEntry{{
					Bucket: corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD, Key: "record", Revision: "rev-1", Data: initialRaw,
				}},
			},
		}}},
	})
	unlock := func(effects []*corev1.Effect, what string) {
		t.Helper()
		pending := pendingKeyAgree(effects)
		if pending == nil || pending.MlkemKeyKind == corev1.SecurityKeyKind_SECURITY_KEY_KIND_UNSPECIFIED {
			t.Fatalf("%s: expected a pending hybrid key agreement, got %+v", what, pending)
		}
		if e.secEngine.PeerPSKReady() || e.ensureTransportCoord().CodecReady() {
			t.Fatalf("%s: peer psk or transport codec present while the content key is locked", what)
		}
		actor.holdAgree = false
		pumpSecurityEffects(t, e, actor, nowMs, StepResult{Effects: []*corev1.Effect{{Domain: &corev1.Effect_Security{Security: &corev1.SecurityEffect{
			Effect: &corev1.SecurityEffect_SecurityKeyAgree{SecurityKeyAgree: pending},
		}}}}})
		actor.holdAgree = true
		if !e.secEngine.PeerPSKReady() {
			t.Fatalf("%s: content key not unlocked after the hybrid key agreement", what)
		}
		if !e.ensureTransportCoord().CodecReady() {
			t.Fatalf("%s: transport got no codec after the PQ content key unlocked", what)
		}
	}
	effects, _ := pumpSecurityEffects(t, e, actor, nowMs, storRes)
	unlock(effects, "fresh PQ head")

	update := applyTestSecurityRecord(e, nowMs, security.RecordUpdate{
		Direct:            true,
		NetworkGeneration: 1,
		Account:           rotated.Pin.Account,
		Domain:            rotated.Pin.Domain[:],
		Genesis:           rotated.Pin.Genesis[:],
		States:            rotated.States,
		RecoveryProofs:    rotated.RecoveryProofs,
		Lease:             rotated.Lease,
		FloorMs:           rotated.FloorMs,
		SelfMLKemPub:      rotated.DeviceMLKemPub,
	})
	effects, _ = pumpSecurityEffects(t, e, actor, nowMs, update)
	unlock(effects, "head with a new content epoch")
}
